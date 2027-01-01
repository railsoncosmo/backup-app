package web

import (
	"log"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/railsoncosmo/hub-backup/internal/auth"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

// Ações da conta: trocar a senha, desativar as duas etapas e gerar outros códigos.
// Cada uma é uma página, que o perfil abre num modal.

const minPassword = 12

type accountForm struct {
	Action  string // password, disable ou codes
	User    string
	Code    bool // pede também o código do aplicativo
	Min     int
	Problem string
}

func (s *Server) accountPage(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { s.accountForm(w, r, action, "") }
}

func (s *Server) accountForm(w http.ResponseWriter, r *http.Request, action, problem string) {
	tf, err := s.Store.GetTwoFactor(r.Context(), s.Cfg.Admin.User)
	if err != nil {
		s.fail(w, err)
		return
	}
	if action != "password" && !tf.Enabled {
		http.Redirect(w, r, "/profile", http.StatusSeeOther)
		return
	}
	title := map[string]string{"password": "Alterar senha", "disable": "Desativar verificação em duas etapas", "codes": "Gerar novos códigos"}[action]
	s.render(w, r, "account_form", page{Title: title, Data: accountForm{Action: action, User: s.Cfg.Admin.User, Code: tf.Enabled, Min: minPassword, Problem: problem}})
}

func (s *Server) passwordChange(w http.ResponseWriter, r *http.Request) {
	ctx, user := r.Context(), s.Cfg.Admin.User
	next := r.PostFormValue("new")
	// Antes de gastar o código do aplicativo com uma senha que não serviria.
	switch {
	case utf8.RuneCountInString(next) < minPassword:
		s.accountForm(w, r, "password", "A nova senha precisa de pelo menos 12 caracteres.")
		return
	case next != r.PostFormValue("again"):
		s.accountForm(w, r, "password", "A confirmação não é igual à nova senha.")
		return
	case next == r.PostFormValue("password"):
		s.accountForm(w, r, "password", "A nova senha é igual à atual.")
		return
	}
	tf, err := s.Store.GetTwoFactor(ctx, user)
	var problem string
	if err == nil {
		problem, err = s.reauth(r, tf.Enabled)
	}
	if err == nil && problem != "" {
		s.accountForm(w, r, "password", problem)
		return
	}
	var hash string
	if err == nil {
		hash, err = auth.HashPassword(next)
	}
	if err == nil {
		cur, _ := ctx.Value(sessionKey{}).(store.Session)
		err = s.Store.SetPassword(ctx, user, store.Password{Hash: hash, Base: auth.Digest(s.Cfg.Admin.PasswordHash), ChangedAt: time.Now()}, cur.Hash, s.credOf(hash))
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	dropInitialPassword(s.Cfg)
	s.rememberDevice(w, r) // a identificação anterior valia para a senha antiga
	log.Printf("senha do painel alterada de %s", s.clientIP(r))
	setFlash(w, "✔ Senha alterada. As outras sessões foram encerradas.")
	http.Redirect(w, r, "/profile", http.StatusSeeOther)
}

func (s *Server) twoFactorDisable(w http.ResponseWriter, r *http.Request) {
	problem, err := s.reauth(r, true)
	if err == nil && problem == "" {
		err = s.Store.DisableTwoFactor(r.Context(), s.Cfg.Admin.User)
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	if problem != "" {
		s.accountForm(w, r, "disable", problem)
		return
	}
	log.Printf("verificação em duas etapas desativada de %s", s.clientIP(r))
	setFlash(w, "✔ Verificação em duas etapas desativada.")
	http.Redirect(w, r, "/profile", http.StatusSeeOther)
}

// twoFactorCodes troca os códigos de recuperação; os antigos deixam de valer.
func (s *Server) twoFactorCodes(w http.ResponseWriter, r *http.Request) {
	ctx, user := r.Context(), s.Cfg.Admin.User
	tf, err := s.Store.GetTwoFactor(ctx, user)
	if err == nil && !tf.Enabled {
		http.Redirect(w, r, "/profile", http.StatusSeeOther)
		return
	}
	var problem string
	if err == nil {
		problem, err = s.reauth(r, true)
	}
	if err == nil && problem != "" {
		s.accountForm(w, r, "codes", problem)
		return
	}
	codes, hashes := newCodes()
	if err == nil {
		err = s.Store.EnableTwoFactor(ctx, user, hashes)
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	log.Printf("códigos de recuperação gerados de novo de %s", s.clientIP(r))
	s.render(w, r, "two_factor", page{Title: "Códigos de recuperação", Data: twoFactorData{Codes: codes, Renew: true}})
}
