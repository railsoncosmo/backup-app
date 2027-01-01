package notify

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/railsoncosmo/hub-backup/internal/notify/notifytest"
	"github.com/railsoncosmo/hub-backup/internal/secret"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

var ctx = context.Background()

func setup(t *testing.T) (*Service, *notifytest.Bot) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "b.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	box, _ := secret.New(strings.Repeat("ab", 32))
	bot := notifytest.New(t)
	return &Service{Store: st, Box: box, Location: time.UTC, Host: "painel", Bytes: func(int64) string { return "5 MiB" }, API: bot.URL, Backoff: time.Millisecond}, bot
}

func connect(t *testing.T) (*Service, *notifytest.Bot) {
	t.Helper()
	s, bot := setup(t)
	if err := s.SetBot(ctx, " "+notifytest.Token+"\n"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetChat(ctx, "77"); err != nil {
		t.Fatal(err)
	}
	if got := bot.Sent(); len(got) != 1 || !strings.HasPrefix(got[0], "77: ") {
		t.Fatalf("confirmação: %q", got)
	}
	return s, bot
}

func config(t *testing.T, s *Service) store.Telegram {
	t.Helper()
	c, err := s.Store.GetTelegram(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestConnect(t *testing.T) {
	s, bot := setup(t)
	if err := s.SetChat(ctx, "77"); err != ErrNotReady {
		t.Errorf("sem bot: %v", err)
	}
	for _, tok := range []string{"", "abc", "123456789:../../x", strings.Replace(notifytest.Token, "AAH", "AAX", 1)} {
		if err := s.SetBot(ctx, tok); err == nil {
			t.Errorf("aceitou %q", tok)
		}
	}
	if len(config(t, s).Token) != 0 {
		t.Fatal("guardou um token recusado")
	}
	if err := s.SetBot(ctx, notifytest.Token); err != nil {
		t.Fatal(err)
	}
	c := config(t, s)
	if c.Bot != "loja_backup_bot" || Active(c) || strings.Contains(string(c.Token), "AAH") {
		t.Errorf("%+v", c)
	}
	// Conversa inexistente ou que recusa a mensagem não é guardada.
	if err := s.SetChat(ctx, "404"); err == nil || !strings.Contains(err.Error(), "não encontrou") {
		t.Errorf("%v", err)
	}
	bot.Fail(403, "Forbidden: bot was blocked by the user")
	if err := s.SetChat(ctx, "77"); err == nil || config(t, s).ChatID != "" {
		t.Errorf("%v", err)
	}
	if err := s.SetChat(ctx, "77"); err != nil {
		t.Fatal(err)
	}
	if c = config(t, s); c.ChatName != "Ana Souza" || !Active(c) {
		t.Errorf("%+v", c)
	}
	// Mesmo bot mantém a conversa; outro bot pede uma nova.
	if err := s.SetBot(ctx, notifytest.Token); err != nil || config(t, s).ChatID != "77" {
		t.Errorf("mesmo bot: %v", err)
	}
	bot.SetName("outro_bot")
	if err := s.SetBot(ctx, notifytest.Token); err != nil || config(t, s).ChatID != "" {
		t.Errorf("outro bot: %v", err)
	}
}

func TestChats(t *testing.T) {
	s, bot := connect(t)
	bot.SetUpdates(`[
		{"message":{"chat":{"id":1,"type":"private","first_name":"Ana"}}},
		{"my_chat_member":{"chat":{"id":-2,"type":"group","title":"Saiu"},"new_chat_member":{"status":"member"}}},
		{"my_chat_member":{"chat":{"id":-3,"type":"supergroup","title":"Equipe"},"new_chat_member":{"status":"member"}}},
		{"my_chat_member":{"chat":{"id":-2,"type":"group","title":"Saiu"},"new_chat_member":{"status":"left"}}},
		{"message":{"chat":{"id":1,"type":"private","first_name":"Ana"}}},
		{"edited_message":{}}]`)
	got, err := s.Chats(ctx)
	if err != nil || len(got) != 2 || got[0] != (Chat{"1", "Ana", "Conversa"}) || got[1] != (Chat{"-3", "Equipe", "Grupo"}) {
		t.Errorf("%v %v", got, err)
	}
}

func TestTemplate(t *testing.T) {
	if got := Render("{{backup}} {{ erro }} {{tamanho}} {{outra}}", map[string]string{"backup": "{{erro}}", "erro": "x", "tamanho": ""}); got != "{{erro}} x — {{outra}}" {
		t.Error(got)
	}
	for tpl, want := range map[string]string{" \n": "Escreva", "{{backpu}}": "{{backpu}}", strings.Repeat("é", 2001): "2000", strings.Repeat("é", 2000): "", DefaultSuccess: "", DefaultFailure: ""} {
		if got := Check(tpl); (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Errorf("%.20q: %q", tpl, got)
		}
	}
}

func finish(t *testing.T, s *Service, status, msg string) int64 {
	t.Helper()
	id, err := s.Store.CreateRun(ctx, 0, "Loja", store.TriggerManual)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Store.FinishRun(ctx, store.Run{ID: id, Status: status, Error: msg, BytesAdded: 5, File: "backups/x.sql.gz"}); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestFinished(t *testing.T) {
	s, bot := connect(t)
	for _, c := range []struct {
		name               string
		onSuccess, onFail  bool
		status, msg, wants string // wants vazio = nenhum aviso
	}{
		{"sucesso", true, true, store.StatusSuccess, "", "✅ Backup concluído: Loja"},
		{"sucesso desligado", false, true, store.StatusSuccess, "", ""},
		{"falha", true, true, store.StatusFailed, "sem espaço", "Erro: sem espaço"},
		{"interrompido", true, true, store.StatusInterrupted, "desligou", "Erro: desligou"},
		{"falha desligada", true, false, store.StatusFailed, "sem espaço", ""},
		{"ressalva", true, true, store.StatusSuccess, "encolheu", "⚠️ encolheu"},
		{"ressalva só com falhas", false, true, store.StatusSuccess, "encolheu", "⚠️ Confira o backup Loja"},
		{"tudo desligado", false, false, store.StatusFailed, "x", ""},
	} {
		cfg := config(t, s)
		cfg.OnSuccess, cfg.OnFailure = c.onSuccess, c.onFail
		if err := s.Store.SaveTelegram(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		if err := s.Finished(ctx, finish(t, s, c.status, c.msg)); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		got := bot.Sent()
		if (c.wants == "") != (len(got) == 0) || !strings.Contains(strings.Join(got, ""), c.wants) {
			t.Errorf("%s: %q", c.name, got)
		}
		for _, m := range got {
			if strings.Contains(m, "{{") {
				t.Errorf("%s: sobrou variável em %q", c.name, m)
			}
		}
	}
}

func TestDeliver(t *testing.T) {
	s, bot := connect(t)
	id := finish(t, s, store.StatusFailed, strings.Repeat("😀", 5000))
	bot.Fail(500, "x")
	bot.Fail(429, "x")
	if err := s.Finished(ctx, id); err != nil {
		t.Fatalf("falha passageira: %v", err)
	}
	if got := bot.Sent(); len(got) != 1 || len(utf16.Encode([]rune(got[0]))) > maxText+4 {
		t.Errorf("%d mensagens", len(got))
	}
	bot.Fail(403, "blocked")
	if err := s.Finished(ctx, id); err == nil || len(bot.Sent()) != 0 {
		t.Errorf("recusa definitiva foi repetida: %v", err)
	}
	if !strings.Contains(config(t, s).LastError, "bloqueado") {
		t.Error("o perfil não mostraria o problema")
	}
	if err := s.Alert(ctx, "Loja", "container parado"); err != nil || config(t, s).LastError != "" {
		t.Errorf("deveria limpar o erro: %v", err)
	}
	// Fora do ar: o erro não pode trazer o endereço, que contém o token.
	s.API = "http://127.0.0.1:1"
	if err := s.Alert(ctx, "Loja", "x"); err == nil || strings.Contains(err.Error(), "AAH") || strings.Contains(config(t, s).LastError, "AAH") {
		t.Errorf("%v", err)
	}
}

func TestSendCuts(t *testing.T) {
	s, bot := connect(t)
	if err := s.client(notifytest.Token).send(ctx, "1", "a"+strings.Repeat("😀", 3000)); err != nil {
		t.Fatal(err)
	}
	got := strings.TrimPrefix(bot.Sent()[0], "1: ")
	if n := len(utf16.Encode([]rune(got))); n > maxText || strings.Contains(got, "\uFFFD") || !strings.HasSuffix(got, "…") {
		t.Errorf("%d unidades", n)
	}
}
