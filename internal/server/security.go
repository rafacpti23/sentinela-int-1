package server

import (
	"net/http"
	"strings"
	"time"
)

const installFail2banScript = `set -eu
if command -v fail2ban-client >/dev/null 2>&1; then echo "RESULT=already-installed"; exit 0; fi
if command -v apt-get >/dev/null 2>&1; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -y
  apt-get install -y fail2ban
elif command -v dnf >/dev/null 2>&1; then
  dnf install -y fail2ban
elif command -v yum >/dev/null 2>&1; then
  yum install -y epel-release || true
  yum install -y fail2ban
else
  echo "Não foi possível identificar apt, dnf ou yum para instalar fail2ban" >&2; exit 1
fi
systemctl enable --now fail2ban || systemctl enable --now fail2ban.service
echo "RESULT=installed"`

// Instala firewall sem ativá-lo: ativar um firewall sem validar as portas SSH e da aplicação
// pode cortar o acesso remoto. A configuração das regras continua sendo uma ação explícita.
const installFirewallScript = `set -eu
if command -v apt-get >/dev/null 2>&1; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -y
  apt-get install -y ufw
  echo "RESULT=installed-ufw"
elif command -v dnf >/dev/null 2>&1; then
  dnf install -y firewalld
  echo "RESULT=installed-firewalld"
elif command -v yum >/dev/null 2>&1; then
  yum install -y firewalld
  echo "RESULT=installed-firewalld"
else
  echo "Não foi possível identificar apt, dnf ou yum para instalar um firewall" >&2; exit 1
fi`

func (a *App) hSecurityInstall(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password  string `json:"password"`
		Component string `json:"component"`
	}
	if !readJSON(w, r, &in, 1<<12) {
		return
	}
	in.Component = strings.ToLower(strings.TrimSpace(in.Component))
	if in.Component != "fail2ban" && in.Component != "firewall" {
		writeErr(w, 422, "Componente de segurança inválido.")
		return
	}
	s, ok := a.getServer(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "Servidor não encontrado.")
		return
	}
	if !a.confirmAdmin(w, r, in.Password) {
		return
	}
	if s.Report == nil {
		writeErr(w, 409, "Aguarde o primeiro relatório do agente antes de instalar componentes.")
		return
	}
	if in.Component == "fail2ban" && s.Report.Fail2ban.Installed {
		writeErr(w, 409, "O fail2ban já está instalado neste servidor.")
		return
	}
	if in.Component == "firewall" && s.Report.Firewall.Kind != "nenhum" {
		writeErr(w, 409, "Um firewall já foi detectado neste servidor.")
		return
	}
	unlock, ok := a.lockServer(s.ID)
	if !ok {
		writeErr(w, 409, "Já existe uma consulta ou alteração em andamento neste servidor.")
		return
	}
	defer unlock()
	c, p, pr, err := a.open(&s)
	if err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	defer c.Close()
	script := installFail2banScript
	if in.Component == "firewall" {
		script = installFirewallScript
	}
	out, err := runAsRootT(c, pr, p.Password, script, nil, 8*time.Minute)
	if err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	result := marker(out, "RESULT=")
	if result == "" {
		result = "installed"
	}
	detail := "Instalação de " + in.Component + " concluída (" + result + ")"
	if in.Component == "firewall" {
		detail += ". Firewall permanece desativado até a configuração segura das regras."
	}
	a.store.Update(func(d *Data) {
		d.addEvent(Event{ServerID: s.ID, Kind: "admin", IP: a.clientIP(r), Detail: detail})
	})
	writeJSON(w, 200, map[string]any{"ok": true, "component": in.Component, "result": result, "message": detail})
}
