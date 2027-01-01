package web

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/auth"
	"github.com/railsoncosmo/hub-backup/internal/config"
	"github.com/railsoncosmo/hub-backup/internal/dest"
	"github.com/railsoncosmo/hub-backup/internal/events"
	"github.com/railsoncosmo/hub-backup/internal/runner"
	"github.com/railsoncosmo/hub-backup/internal/secret"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

const testPass = "senha-de-teste-123"

var testHash, _ = auth.HashPassword(testPass)

func accessServer(t *testing.T) *Server {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "b.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	pages, err := ParseTemplates(time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	box, _ := secret.New(strings.Repeat("ab", 32))
	cfg := &config.Config{Location: time.UTC, SessionSecret: strings.Repeat("s", 40), TrustedProxies: []string{"127.0.0.1"}}
	cfg.Admin.User, cfg.Admin.PasswordHash = "admin", testHash
	return &Server{Cfg: cfg, Store: st, pages: pages, access: newAccess(), servers: newServerTools(), Dest: &dest.Service{Store: st, Box: box},
		Runner: &runner.Runner{Events: events.NewHub()}}
}

func testSession(t *testing.T, s *Server) string {
	t.Helper()
	tok := auth.NewToken()
	if err := s.Store.CreateSession(context.Background(), store.Session{Hash: auth.Digest(tok), User: "admin", Cred: s.cred(),
		CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	return tok
}

// browser guarda cookies e não segue redirecionamentos.
type browser struct {
	t    *testing.T
	c    *http.Client
	base string
	ip   string
}

func newBrowser(t *testing.T, base, ip string) *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{t: t, base: base, ip: ip, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// do devolve o status, para onde redirecionou e o corpo.
func (b *browser) do(method, path string, form url.Values) (int, string, string) {
	b.t.Helper()
	req, _ := http.NewRequest(method, b.base+path, strings.NewReader(form.Encode()))
	req.Header.Set("X-Forwarded-For", b.ip)
	if method == "POST" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", b.base)
	}
	res, err := b.c.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer res.Body.Close()
	body := new(strings.Builder)
	_, _ = io.Copy(body, res.Body)
	return res.StatusCode, res.Header.Get("Location"), body.String()
}

func (b *browser) login(pass string) (int, string) {
	code, loc, _ := b.do("POST", "/login", url.Values{"user": {"admin"}, "password": {pass}})
	return code, loc
}

func (b *browser) inside() bool {
	code, _, _ := b.do("GET", "/profile", nil)
	return code == 200
}

func serve(t *testing.T, s *Server) string {
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestLoginLimit(t *testing.T) {
	s := accessServer(t)
	base := serve(t, s)
	bad := newBrowser(t, base, "203.0.113.7")
	for i := range 5 {
		if code, _ := bad.login("errada"); code != 401 {
			t.Fatalf("tentativa %d: %d", i, code)
		}
	}
	if code, _ := bad.login(testPass); code != 429 {
		t.Errorf("senha certa depois do bloqueio: %d, quero 429", code)
	}
	// inventar o começo do X-Forwarded-For não muda o endereço
	bad.ip = "198.51.100.1, 203.0.113.7"
	if code, _ := bad.login(testPass); code != 429 {
		t.Errorf("cabeçalho forjado furou o bloqueio: %d", code)
	}
	good := newBrowser(t, base, "203.0.113.8")
	if code, loc := good.login(testPass); code != 303 || loc != "/" || !good.inside() {
		t.Errorf("outro endereço foi afetado: %d %s", code, loc)
	}
	// login vindo de outro site
	req, _ := http.NewRequest("POST", base+"/login", nil)
	req.Header.Set("Origin", "https://outro.example")
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 403 {
		t.Errorf("aceitou outra origem: %v %v", res, err)
	}
}

func TestSessionsReallyEnd(t *testing.T) {
	s := accessServer(t)
	base := serve(t, s)
	a, b := newBrowser(t, base, "203.0.113.1"), newBrowser(t, base, "203.0.113.2")
	a.login(testPass)
	b.login(testPass)
	u, _ := url.Parse(base)
	stolen := a.c.Jar.Cookies(u)
	if _, _, body := a.do("GET", "/profile", nil); !strings.Contains(body, "203.0.113.2") {
		t.Error("o perfil não lista a outra sessão")
	}
	a.do("POST", "/logout", nil)
	a.c.Jar.SetCookies(u, stolen)
	if a.inside() {
		t.Error("o cookie copiado continua valendo depois de sair")
	}
	a.login(testPass)
	a.do("POST", "/profile/sessions/revoke", nil)
	if b.inside() || !a.inside() {
		t.Error("encerrar as outras deveria tirar só a outra")
	}
	s.Cfg.Admin.PasswordHash, _ = auth.HashPassword("outra-senha-qualquer")
	if a.inside() {
		t.Error("trocar a senha não encerrou a sessão")
	}
}

func TestTwoFactor(t *testing.T) {
	s := accessServer(t)
	base, ctx := serve(t, s), context.Background()
	a := newBrowser(t, base, "203.0.113.1")
	a.login(testPass)
	a.do("POST", "/profile/2fa/start", nil)
	if code, _, body := a.do("GET", "/profile/2fa", nil); code != 200 || !strings.Contains(body, `src="data:image/png;base64,`) {
		t.Fatalf("tela de ativação: %d", code)
	}
	tf, _ := s.Store.GetTwoFactor(ctx, "admin")
	raw, _ := s.Dest.Box.Open(tf.Secret)
	now := func() string { return auth.TOTPCode(string(raw), time.Now()) }
	enable := func(pass, code string) string {
		_, _, body := a.do("POST", "/profile/2fa/enable", url.Values{"password": {pass}, "code": {code}})
		return body
	}
	if enable("errada", now()); must(s.Store.GetTwoFactor(ctx, "admin")).Enabled {
		t.Fatal("ativou com a senha errada")
	}
	if enable(testPass, "000"); must(s.Store.GetTwoFactor(ctx, "admin")).Enabled {
		t.Fatal("ativou sem código válido")
	}
	used := now()
	codes := regexp.MustCompile(`[a-z2-7]{4}(-[a-z2-7]{4}){3}`).FindAllString(enable(testPass, used), -1)
	if len(codes) != 10 {
		t.Fatalf("códigos de recuperação: %v", codes)
	}

	b := newBrowser(t, base, "203.0.113.2")
	second := func(code string) int { c, _, _ := b.do("POST", "/login/code", url.Values{"code": {code}}); return c }
	if code, loc := b.login(testPass); code != 303 || loc != "/login/code" || b.inside() {
		t.Fatalf("só a senha não pode bastar: %d %s", code, loc)
	}
	if second(used) != 401 {
		t.Error("o mesmo código valeu duas vezes")
	}
	if second(strings.ToUpper(codes[0])) != 303 || !b.inside() {
		t.Error("código de recuperação recusado")
	}
	c := newBrowser(t, base, "203.0.113.3")
	if code, loc, _ := c.do("POST", "/login/code", url.Values{"code": {codes[1]}}); code != 303 || loc != "/login" || c.inside() {
		t.Error("entrou com o código sem passar pela senha")
	}
	c.login(testPass)
	if code, _, _ := c.do("POST", "/login/code", url.Values{"code": {codes[0]}}); code != 401 {
		t.Error("código de recuperação valeu duas vezes")
	}
	// começar de novo não troca o segredo de quem já ativou
	a.do("POST", "/profile/2fa/start", nil)
	if got := must(s.Store.GetTwoFactor(ctx, "admin")); !got.Enabled || string(got.Secret) != string(tf.Secret) {
		t.Error("a ativação foi refeita sem código")
	}
	a.do("POST", "/profile/2fa/disable", url.Values{"password": {testPass}, "code": {"123"}})
	if !must(s.Store.GetTwoFactor(ctx, "admin")).Enabled {
		t.Error("desativou sem código")
	}
	a.do("POST", "/profile/2fa/disable", url.Values{"password": {testPass}, "code": {codes[2]}})
	if must(s.Store.GetTwoFactor(ctx, "admin")).Enabled {
		t.Error("não desativou com senha e código")
	}
}

func TestClientIP(t *testing.T) {
	s := &Server{Cfg: &config.Config{TrustedProxies: []string{"127.0.0.1", "10.0.0.2"}}}
	for _, c := range []struct{ remote, xff, want string }{
		{"203.0.113.9:1", "1.2.3.4", "203.0.113.9"}, // direto da internet: o cabeçalho não vale
		{"127.0.0.1:1", "1.2.3.4, 203.0.113.9", "203.0.113.9"},
		{"127.0.0.1:1", "", "127.0.0.1"},
		{"10.0.0.2:1", "203.0.113.9", "203.0.113.9"},
		{"127.0.0.1:1", "203.0.113.9, 10.0.0.2", "203.0.113.9"},
		{"127.0.0.1:1", "lixo", "127.0.0.1"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		r.Header.Set("X-Forwarded-For", c.xff)
		if got := s.clientIP(r); got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
	if limitKey("2001:db8:1:2:3::1") != limitKey("2001:db8:1:2:ffff::9") {
		t.Error("endereços do mesmo /64 deveriam contar juntos")
	}
}

// Atrás do HTTPS, o cookie só viaja criptografado.
func TestSecureCookie(t *testing.T) {
	s := accessServer(t)
	r := httptest.NewRequest("POST", "https://backup.example/login", strings.NewReader("user=admin&password="+testPass))
	r.TLS, r.RemoteAddr = nil, "127.0.0.1:1"
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("Origin", "https://backup.example")
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	ck := w.Header().Get("Set-Cookie")
	if w.Code != 303 || !strings.Contains(ck, "Secure") || !strings.Contains(ck, "HttpOnly") || w.Header().Get("Strict-Transport-Security") == "" {
		t.Errorf("%d %s", w.Code, ck)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
