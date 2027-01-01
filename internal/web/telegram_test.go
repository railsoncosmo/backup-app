package web

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/notify"
	"github.com/railsoncosmo/hub-backup/internal/notify/notifytest"
)

func telegramServer(t *testing.T) (*Server, *notifytest.Bot) {
	s, bot := accessServer(t), notifytest.New(t)
	s.Notify = &notify.Service{Store: s.Store, Box: s.Dest.Box, Location: time.UTC, Host: "painel", API: bot.URL, Bytes: func(int64) string { return "" }}
	return s, bot
}

func TestTelegramSteps(t *testing.T) {
	s, bot := telegramServer(t)
	a, ctx := newBrowser(t, serve(t, s), "203.0.113.1"), context.Background()
	if code, loc, _ := a.do("POST", "/profile/telegram/bot", url.Values{"token": {notifytest.Token}}); code != 303 || loc != "/login" {
		t.Fatalf("sem login: %d %s", code, loc)
	}
	a.login(testPass)
	page := func(method, path string, form url.Values, wants ...string) {
		t.Helper()
		code, _, body := a.do(method, path, form)
		for _, w := range wants {
			if code != 200 || !strings.Contains(body, w) {
				t.Errorf("%s %s: %d, faltou %q", method, path, code, w)
			}
		}
		if strings.Contains(body, "AAHtoken") {
			t.Errorf("%s %s mostrou o token", method, path)
		}
	}
	const base = "/profile/telegram"
	page("GET", "/profile", nil, "Telegram", "Desativado")
	page("GET", base+"?passo=mensagens", nil, "Crie um bot") // passo fechado
	page("POST", base+"/bot", url.Values{"token": {"abc"}}, "não parece um token")
	if code, loc, _ := a.do("POST", base+"/bot", url.Values{"token": {notifytest.Token}}); code != 303 || loc != base+"?passo=conversa" {
		t.Fatalf("bot: %d %s", code, loc)
	}
	page("GET", "/profile", nil, "Incompleto")
	page("POST", base+"/find", nil, "Nenhuma conversa encontrada")
	bot.SetUpdates(`[{"message":{"chat":{"id":77,"type":"private","first_name":"<b>Ana</b>"}}}]`)
	page("POST", base+"/find", nil, "&lt;b&gt;Ana", `value="77"`)
	if code, _, _ := a.do("POST", base+"/chat", url.Values{"chat": {"77"}}); code != 303 {
		t.Fatalf("conversa: %d", code)
	}
	bot.Sent()
	page("GET", base, nil, "Backup concluído: {{backup}}", "Backup concluído: Banco da loja", `data-var="erro"`)
	page("GET", "/profile", nil, "Ativado")

	form := url.Values{"success": {"ok {{backup}}\r\nfim"}, "failure": {"ruim {{erro}}"}, "on_failure": {"1"}}
	form.Set("test", "success")
	page("POST", base+"/messages", form, "Teste enviado")
	if got := bot.Sent(); len(got) != 1 || !strings.Contains(got[0], "ok Banco da loja\nfim") {
		t.Errorf("teste: %q", got)
	}
	if c := must(s.Store.GetTelegram(ctx)); c.Success != notify.DefaultSuccess {
		t.Error("o teste salvou a mensagem")
	}
	form.Del("test")
	form.Set("failure", "{{nada}}")
	page("POST", base+"/messages", form, "Nada foi salvo", "{{nada}} não existe", "ok {{backup}}")
	form.Set("failure", "ruim {{erro}}")
	if code, _, _ := a.do("POST", base+"/messages", form); code != 303 {
		t.Fatalf("salvar: %d", code)
	}
	if c := must(s.Store.GetTelegram(ctx)); c.Success != "ok {{backup}}\nfim" || c.OnSuccess || !c.OnFailure {
		t.Errorf("%+v", c)
	}
	a.do("POST", base+"/delete", nil)
	if c := must(s.Store.GetTelegram(ctx)); len(c.Token) != 0 || c.ChatID != "" {
		t.Error("desconectar deixou dados")
	}
	page("GET", "/profile", nil, "Desativado")
}
