package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/auth"
)

func (b *browser) cookie(name string) *http.Cookie {
	u, _ := url.Parse(b.base + "/login")
	for _, c := range b.c.Jar.Cookies(u) {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func (b *browser) set(name, value string) {
	u, _ := url.Parse(b.base + "/login")
	b.c.Jar.SetCookies(u, []*http.Cookie{{Name: name, Value: value, Path: "/login"}})
}

// flood esgota o teto geral a partir de vários endereços.
func flood(t *testing.T, s *Server, base string) {
	t.Helper()
	s.access.all.Max = 3
	for i := range 5 {
		newBrowser(t, base, fmt.Sprintf("198.51.100.%d", i)).login("errada")
	}
}

func TestAtaqueNaoBloqueiaQuemJaEntrou(t *testing.T) {
	s := accessServer(t)
	base := serve(t, s)
	owner := newBrowser(t, base, "203.0.113.1")
	owner.login(testPass)
	owner.do("POST", "/logout", nil)
	if owner.inside() {
		t.Fatal("o cookie do navegador deu acesso sem senha")
	}
	flood(t, s, base)
	if code, _ := newBrowser(t, base, "203.0.113.2").login(testPass); code != 429 {
		t.Fatalf("o teto deveria estar esgotado: %d", code)
	}
	// nem o endereço dele bloqueado (mesma rede do atacante) impede
	for range 6 {
		newBrowser(t, base, "203.0.113.1").login("errada")
	}
	// nem a fila de conferência ocupada por estranhos
	s.access.hashes <- struct{}{}
	s.access.hashes <- struct{}{}
	owner.c.Timeout = 20 * time.Second
	if code, _ := owner.login(testPass); code != 303 || !owner.inside() {
		t.Errorf("o dono ficou de fora: %d", code)
	}
}

func TestNavegadorConhecidoTambemTemLimite(t *testing.T) {
	s := accessServer(t)
	base := serve(t, s)
	b := newBrowser(t, base, "203.0.113.1")
	b.login(testPass)
	first := s.deviceOf(b.cookie(deviceCookie))
	b.login(testPass)
	if again := s.deviceOf(b.cookie(deviceCookie)); first == "" || again != first {
		t.Error("entrar de novo criou outra contagem")
	}
	for i := range 6 {
		b.ip = fmt.Sprintf("203.0.113.%d", 10+i) // trocar de endereço não ajuda
		code, _ := b.login("errada")
		if want := map[bool]int{true: 401, false: 429}[i < 5]; code != want {
			t.Errorf("tentativa %d: %d, quero %d", i, code, want)
		}
	}
}

func (s *Server) deviceOf(c *http.Cookie) string {
	r, _ := http.NewRequest("GET", "/login", nil)
	if c != nil {
		r.AddCookie(c)
	}
	return s.device(r)
}

func TestCookieDeNavegadorInvalido(t *testing.T) {
	s := accessServer(t)
	base := serve(t, s)
	b := newBrowser(t, base, "203.0.113.1")
	b.login(testPass)
	good := b.cookie(deviceCookie).Value
	flood(t, s, base)
	for name, v := range map[string]string{
		"inventado":             "abc",
		"adulterado":            good[:len(good)-6] + "AAAAAA",
		"passe das duas etapas": s.tickets().Issue(s.cred() + ".x"),
		"vencido":               auth.Sessions{Secret: s.devices().Secret, TTL: -time.Minute}.Issue(s.cred() + ".x"),
		"de outra senha":        s.devices().Issue(s.credOf("outro") + ".x"),
	} {
		x := newBrowser(t, base, "203.0.113.9")
		x.set(deviceCookie, v)
		if code, _ := x.login(testPass); code != 429 {
			t.Errorf("%s: %d, quero 429", name, code)
		}
	}
	// e o do navegador não serve no lugar do passe das duas etapas
	x := newBrowser(t, base, "203.0.113.9")
	x.set(ticketCookie, good)
	if _, loc, _ := x.do("POST", "/login/code", url.Values{"code": {"123456"}}); loc != "/login" {
		t.Error("o cookie do navegador passou pela senha")
	}
}

// Quem sabe a senha e erra os códigos não impede o dono de entrar nem de trocar a senha.
func TestAtaqueAoCodigoNaoBloqueiaODono(t *testing.T) {
	s := accessServer(t)
	base := serve(t, s)
	owner := newBrowser(t, base, "203.0.113.1")
	owner.login(testPass)
	owner.do("POST", "/profile/2fa/start", nil)
	tf, _ := s.Store.GetTwoFactor(t.Context(), "admin")
	raw, _ := s.Dest.Box.Open(tf.Secret)
	if err := s.Store.EnableTwoFactor(t.Context(), "admin", []string{auth.Digest("reserva1"), auth.Digest("reserva2")}); err != nil {
		t.Fatal(err)
	}
	for range 25 {
		s.access.byUser.Take("admin")
	}
	thief := newBrowser(t, base, "198.51.100.1")
	thief.login(testPass)
	if code, _, _ := thief.do("POST", "/login/code", url.Values{"code": {"000000"}}); code != 429 {
		t.Fatalf("a conta deveria estar em espera: %d", code)
	}

	code := auth.TOTPCode(string(raw), time.Now())
	const next = "uma-senha-bem-nova"
	if st, loc, body := owner.do("POST", "/profile/password", url.Values{"password": {testPass}, "code": {code}, "new": {next}, "again": {next}}); st != 303 || loc != "/profile" {
		t.Fatalf("não trocou a senha: %d %s %s", st, loc, body[:min(len(body), 300)])
	}
	owner.do("POST", "/logout", nil)
	flood(t, s, base)
	if st, loc := owner.login(next); st != 303 || loc != "/login/code" {
		t.Fatalf("senha nova: %d %s", st, loc)
	}
	if st, _, _ := owner.do("POST", "/login/code", url.Values{"code": {"reserva1"}}); st != 303 || !owner.inside() {
		t.Errorf("código do dono recusado: %d", st)
	}
	if c := owner.cookie(deviceCookie); c == nil || strings.Contains(c.Value, "admin") {
		t.Error("cookie do navegador ausente ou com o usuário")
	}
}
