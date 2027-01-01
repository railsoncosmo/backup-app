package web

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/auth"
)

const newPass = "outra-senha-456-longa"

func TestPasswordChange(t *testing.T) {
	s := accessServer(t)
	base := serve(t, s)
	a, b := newBrowser(t, base, "203.0.113.1"), newBrowser(t, base, "203.0.113.2")
	a.login(testPass)
	b.login(testPass)
	change := func(cur, next, again string) (int, string) {
		code, _, body := a.do("POST", "/profile/password", url.Values{"password": {cur}, "new": {next}, "again": {again}})
		return code, body
	}
	for _, c := range [][4]string{
		{"errada", newPass, newPass, "Senha atual incorreta"},
		{testPass, "curta", "curta", "pelo menos 12"},
		{testPass, newPass, newPass + "x", "não é igual"},
		{testPass, testPass, testPass, "igual à atual"},
	} {
		if code, body := change(c[0], c[1], c[2]); code != 200 || !strings.Contains(body, c[3]) {
			t.Errorf("%v: %d, sem a mensagem esperada", c, code)
		}
	}
	if !b.inside() {
		t.Fatal("uma troca recusada encerrou sessões")
	}
	if code, _ := change(testPass, newPass, newPass); code != 303 {
		t.Fatalf("troca: %d", code)
	}
	if !a.inside() || b.inside() {
		t.Error("deveria manter esta sessão e encerrar a outra")
	}
	if code, _ := b.login(testPass); code != 401 {
		t.Errorf("a senha antiga ainda vale: %d", code)
	}
	if code, _ := b.login(newPass); code != 303 || !b.inside() {
		t.Errorf("a senha nova não vale: %d", code)
	}
	// Esqueceu a senha: mudar o arquivo de configuração devolve o acesso.
	s.Cfg.Admin.PasswordHash, _ = auth.HashPassword("senha-do-arquivo-789")
	if a.inside() || b.inside() {
		t.Error("mudar o arquivo não encerrou as sessões")
	}
	if code, _ := a.login(newPass); code != 401 {
		t.Errorf("a senha do painel sobreviveu ao arquivo: %d", code)
	}
	if code, _ := a.login("senha-do-arquivo-789"); code != 303 {
		t.Errorf("a senha do arquivo não vale: %d", code)
	}
}

func TestAccountNeedsCode(t *testing.T) {
	s := accessServer(t)
	base, ctx := serve(t, s), context.Background()
	a := newBrowser(t, base, "203.0.113.1")
	a.login(testPass)
	for _, p := range []string{"/profile/2fa/codes", "/profile/2fa/disable"} {
		if code, loc, _ := a.do("GET", p, nil); code != 303 || loc != "/profile" {
			t.Errorf("%s sem duas etapas: %d %s", p, code, loc)
		}
	}
	if code, _, _ := a.do("POST", "/profile/2fa/codes", url.Values{"password": {testPass}}); code != 303 || must(s.Store.GetTwoFactor(ctx, "admin")).Enabled {
		t.Error("gerar códigos ativou a verificação")
	}
	a.do("POST", "/profile/2fa/start", nil)
	tf := must(s.Store.GetTwoFactor(ctx, "admin"))
	raw, _ := s.Dest.Box.Open(tf.Secret)
	re := regexp.MustCompile(`[a-z2-7]{4}(-[a-z2-7]{4}){3}`)
	_, _, body := a.do("POST", "/profile/2fa/enable", url.Values{"password": {testPass}, "code": {auth.TOTPCode(string(raw), time.Now())}})
	old := re.FindAllString(body, -1)
	if len(old) != 10 {
		t.Fatalf("códigos: %d", len(old))
	}
	if _, _, body := a.do("POST", "/profile/password", url.Values{"password": {testPass}, "new": {newPass}, "again": {newPass}}); !strings.Contains(body, "Código inválido") {
		t.Error("trocou a senha sem o código")
	}
	_, _, body = a.do("POST", "/profile/2fa/codes", url.Values{"password": {testPass}, "code": {old[0]}})
	fresh := re.FindAllString(body, -1)
	if len(fresh) != 10 || must(s.Store.GetTwoFactor(ctx, "admin")).Codes != 10 {
		t.Fatalf("códigos novos: %d", len(fresh))
	}
	if _, _, body := a.do("POST", "/profile/2fa/disable", url.Values{"password": {testPass}, "code": {old[1]}}); !strings.Contains(body, "Código inválido") {
		t.Error("um código antigo ainda vale")
	}
	if code, _, _ := a.do("POST", "/profile/password", url.Values{"password": {testPass}, "new": {newPass}, "again": {newPass}, "code": {fresh[0]}}); code != 303 {
		t.Errorf("troca com senha e código: %d", code)
	}
}
