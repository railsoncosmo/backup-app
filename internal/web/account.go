package web

import (
	"net/http"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/store"
)

const themeCookie = "theme"

// themeOf lê o tema escolhido no menu do perfil (gravado pelo app.js). Vem do
// servidor para a página já abrir na cor certa. Vazio = segue o sistema.
func themeOf(r *http.Request) string {
	if c, err := r.Cookie(themeCookie); err == nil && (c.Value == "light" || c.Value == "dark") {
		return c.Value
	}
	return ""
}

type profileData struct {
	Sessions   []sessionRow
	TwoFactor  store.TwoFactor
	AllCodes   int // quantos códigos de recuperação são gerados
	Telegram   store.Telegram
	PasswordAt time.Time // zero se a senha é a do arquivo de configuração
	Timezone   string
	Host       string // nome desta máquina nos backups
}

func (s *Server) profilePage(w http.ResponseWriter, r *http.Request) {
	d := profileData{Timezone: s.Cfg.Timezone, Host: s.Cfg.Host, AllCodes: recoveryCodes, PasswordAt: s.password().ChangedAt}
	cur, _ := r.Context().Value(sessionKey{}).(store.Session)
	d.Sessions = s.sessionRows(r.Context(), cur)
	var err error
	if d.TwoFactor, err = s.Store.GetTwoFactor(r.Context(), cur.User); err != nil {
		s.fail(w, err)
		return
	}
	if d.Telegram, err = s.Store.GetTelegram(r.Context()); err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, r, "profile", page{Title: "Meu perfil", Data: d})
}
