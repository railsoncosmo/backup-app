package web

import (
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/railsoncosmo/hub-backup/internal/auth"
)

func TestPrimeiroAcesso(t *testing.T) {
	s := accessServer(t)
	s.Cfg.Admin.PasswordHash, s.Cfg.DataDir, s.Cfg.Container, s.SelfName = "", t.TempDir(), true, "meu-backup"
	base, ctx := serve(t, s), t.Context()
	provision := func(want bool) string {
		t.Helper()
		if first, err := Provision(ctx, s.Store, s.Cfg); err != nil || first != want {
			t.Fatalf("Provision = %v %v", first, err)
		}
		b, _ := os.ReadFile(s.Cfg.InitialPasswordPath())
		return strings.TrimSpace(string(b))
	}
	if code, _ := newBrowser(t, base, "203.0.113.1").login(""); code != 401 {
		t.Error("sem senha criada, ninguém pode entrar")
	}
	temp := provision(true)
	if st, _ := os.Stat(s.Cfg.InitialPasswordPath()); len(temp) != 19 || st.Mode().Perm() != 0o600 {
		t.Fatalf("senha %d caracteres, modo %v", len(temp), st.Mode())
	}
	if provision(true) != temp {
		t.Error("reiniciar trocou a senha provisória")
	}

	a, b := newBrowser(t, base, "203.0.113.1"), newBrowser(t, base, "203.0.113.2")
	if _, _, body := a.do("GET", "/login", nil); !strings.Contains(body, "docker exec meu-backup cat") || strings.Contains(body, temp) {
		t.Error("a tela de login não ensina onde está a senha, ou a mostra")
	}
	a.login(temp)
	b.login(temp)
	for _, p := range []string{"/", "/jobs", "/profile", "/connections/new", "/ws", "/profile/password"} {
		if code, loc, _ := a.do("GET", p, nil); code != 303 || loc != setupPath {
			t.Errorf("%s abriu com a senha provisória: %d %s", p, code, loc)
		}
	}
	if _, loc, _ := a.do("POST", "/profile/2fa/start", nil); loc != setupPath {
		t.Error("uma ação passou com a senha provisória")
	}
	if code, _, body := a.do("GET", setupPath, nil); code != 200 || strings.Contains(body, `class="top"`) {
		t.Errorf("tela de criar senha: %d", code)
	}
	const mine = "minha-senha-definitiva"
	set := func(x *browser, n, again string) (string, string) {
		_, loc, body := x.do("POST", setupPath, url.Values{"new": {n}, "again": {again}})
		return loc, body
	}
	for _, v := range [][3]string{{"curta", "curta", "12 caracteres"}, {mine, "outra", "confirmação"}, {temp, temp, "diferente"}} {
		if loc, body := set(a, v[0], v[1]); loc != "" || !strings.Contains(body, v[2]) {
			t.Errorf("aceitou %v", v[:2])
		}
	}
	if loc, _ := set(a, mine, mine); loc != "/" || !a.inside() {
		t.Fatalf("não entrou depois de criar a senha: %s", loc)
	}
	if _, err := os.Stat(s.Cfg.InitialPasswordPath()); !os.IsNotExist(err) {
		t.Error("o arquivo da provisória ficou")
	}
	if set(b, "invasor-escolhe-esta", "invasor-escolhe-esta"); b.inside() {
		t.Error("a outra sessão provisória continuou valendo")
	}
	if code, _ := newBrowser(t, base, "203.0.113.3").login(temp); code != 401 {
		t.Error("a provisória ainda entra")
	}
	// quem já tem senha não troca por aqui, porque não pede a atual
	if loc, _ := set(a, "sem-informar-a-atual", "sem-informar-a-atual"); loc != "/" || !auth.CheckPassword(s.password().Hash, mine) {
		t.Error("trocou a senha real sem pedir a atual")
	}
	provision(false)
	if _, _, body := newBrowser(t, base, "203.0.113.4").do("GET", "/login", nil); strings.Contains(body, "Primeiro acesso") {
		t.Error("a dica continuou depois da troca")
	}

	// esqueceu a senha
	again, err := NewTemporaryPassword(ctx, s.Store, s.Cfg)
	if err != nil || a.inside() {
		t.Errorf("a sessão antiga continua: %v", err)
	}
	c := newBrowser(t, base, "203.0.113.5")
	if code, _ := c.login(mine); code != 401 {
		t.Error("a senha esquecida ainda entra")
	}
	c.login(again)
	if loc, _ := set(c, mine+"2", mine+"2"); loc != "/" || !c.inside() {
		t.Error("não recuperou o acesso")
	}
}

func TestRedeDeProxyConfiavel(t *testing.T) {
	s := accessServer(t)
	s.Cfg.TrustedProxies = []string{"172.18.0.0/16", "10.0.0.2"}
	for ip, want := range map[string]bool{"172.18.0.1": true, "172.19.0.1": false, "10.0.0.2": true, "10.0.0.3": false, "": false} {
		if s.viaProxy(ip) != want {
			t.Errorf("%q: quero %v", ip, want)
		}
	}
}

func TestGoogleSoComHTTPS(t *testing.T) {
	for uri, want := range map[string]bool{"http://203.0.113.5:8080/x": true, "http://painel.lan/x": true, "https://backup.exemplo.com/x": false, "http://localhost:8080/x": false, "http://127.0.0.1:8081/x": false} {
		if (destForm{RedirectURI: uri}).GoogleRefuses() != want {
			t.Errorf("%s: quero %v", uri, want)
		}
	}
}
