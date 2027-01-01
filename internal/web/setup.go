package web

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"time"
	"unicode/utf8"

	"github.com/railsoncosmo/hub-backup/internal/auth"
	"github.com/railsoncosmo/hub-backup/internal/config"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

// Primeiro acesso: o painel cria uma senha provisória e a deixa num arquivo que só
// quem está no servidor lê. Ela só serve para escolher a definitiva, e então some.

const setupPath = "/welcome"

// Provision cria a senha provisória se ainda não houver senha. Devolve true enquanto
// ela não for trocada.
func Provision(ctx context.Context, st *store.Store, cfg *config.Config) (bool, error) {
	if cfg.Admin.PasswordHash != "" {
		return false, nil
	}
	p, err := st.GetPassword(ctx, cfg.Admin.User)
	if err != nil {
		return false, err
	}
	if p.Hash != "" && p.Base == auth.Digest("") {
		if !p.Temporary {
			dropInitialPassword(cfg) // se a remoção falhou da outra vez
			return false, nil
		}
		if _, err := os.Stat(cfg.InitialPasswordPath()); err == nil {
			return true, nil
		}
	}
	_, err = NewTemporaryPassword(ctx, st, cfg)
	return err == nil, err
}

// NewTemporaryPassword troca a senha por uma provisória e encerra as sessões.
func NewTemporaryPassword(ctx context.Context, st *store.Store, cfg *config.Config) (string, error) {
	pass := auth.NewRecoveryCodes(1)[0] // 80 bits, fácil de digitar
	hash, err := auth.HashPassword(pass)
	if err != nil {
		return "", err
	}
	if err := config.WritePrivate(cfg.InitialPasswordPath(), []byte(pass+"\n")); err != nil {
		return "", err
	}
	return pass, st.SetPassword(ctx, cfg.Admin.User, store.Password{Hash: hash, Base: auth.Digest(cfg.Admin.PasswordHash),
		ChangedAt: time.Now(), Temporary: true}, "", "")
}

func dropInitialPassword(cfg *config.Config) {
	if err := os.Remove(cfg.InitialPasswordPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("a senha provisória não vale mais, mas o arquivo não pôde ser apagado: %v", err)
	}
}

// InitialPasswordCommand mostra a senha provisória no terminal do servidor.
func InitialPasswordCommand(cfg *config.Config, container string) string {
	if cfg.Container {
		if container == "" {
			container = "hub-backup"
		}
		return "docker exec " + container + " cat " + cfg.InitialPasswordPath()
	}
	return "sudo cat " + cfg.InitialPasswordPath()
}

type setupData struct {
	User    string
	Min     int
	Problem string
	Plain   bool // acesso sem HTTPS
}

func (s *Server) setupPage(w http.ResponseWriter, r *http.Request) { s.setupForm(w, r, "") }

func (s *Server) setupForm(w http.ResponseWriter, r *http.Request, problem string) {
	if !s.password().Temporary {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	ip := net.ParseIP(host)
	// Só para o aviso: aqui vale até o que um proxy não configurado disser.
	plain := !s.isHTTPS(r) && r.Header.Get("X-Forwarded-Proto") != "https" && host != "localhost" && (ip == nil || !ip.IsLoopback())
	bare := r.WithContext(context.WithValue(r.Context(), userKey{}, "")) // sem o menu: nada mais abre ainda
	s.render(w, bare, "welcome", page{Title: "Crie sua senha", Data: setupData{User: s.Cfg.Admin.User, Min: minPassword, Problem: problem, Plain: plain}})
}

func (s *Server) setupSave(w http.ResponseWriter, r *http.Request) {
	s.access.setup.Lock() // duas pessoas com a provisória: só a primeira escolhe
	defer s.access.setup.Unlock()
	cur := s.password()
	next := r.PostFormValue("new")
	switch {
	case !cur.Temporary: // sem isto, daria para trocar a senha real sem informar a atual
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	case utf8.RuneCountInString(next) < minPassword:
		s.setupForm(w, r, "A senha precisa de pelo menos 12 caracteres.")
		return
	case next != r.PostFormValue("again"):
		s.setupForm(w, r, "A confirmação não é igual à senha.")
		return
	case auth.CheckPassword(cur.Hash, next):
		s.setupForm(w, r, "Escolha uma senha diferente da provisória.")
		return
	}
	hash, err := auth.HashPassword(next)
	if err == nil {
		x, _ := r.Context().Value(sessionKey{}).(store.Session)
		err = s.Store.SetPassword(r.Context(), s.Cfg.Admin.User, store.Password{Hash: hash, Base: auth.Digest(s.Cfg.Admin.PasswordHash), ChangedAt: time.Now()}, x.Hash, s.credOf(hash))
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	dropInitialPassword(s.Cfg)
	s.rememberDevice(w, r)
	log.Printf("senha definitiva criada de %s; a provisória foi apagada", s.clientIP(r))
	setFlash(w, "✔ Senha criada. A provisória foi apagada do servidor.")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
