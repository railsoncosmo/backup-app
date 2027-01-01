// Package notifytest simula o Telegram nos testes.
package notifytest

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const Token = "123456789:AAHtoken-de-mentira-para-os-testes_00"

// Bot responde como a API de bots do Telegram.
type Bot struct {
	URL string

	mu      sync.Mutex
	name    string
	updates string
	sent    []string // "conversa: texto"
	fail    []reply  // próximas recusas de sendMessage
}

type reply struct {
	code int
	desc string
}

func New(t *testing.T) *Bot {
	b := &Bot{name: "loja_backup_bot", updates: "[]"}
	srv := httptest.NewServer(b)
	t.Cleanup(srv.Close)
	b.URL = srv.URL
	return b
}

func (b *Bot) SetName(n string)    { b.mu.Lock(); b.name = n; b.mu.Unlock() }
func (b *Bot) SetUpdates(j string) { b.mu.Lock(); b.updates = j; b.mu.Unlock() }

// Fail recusa os próximos envios, um por chamada.
func (b *Bot) Fail(code int, desc string) {
	b.mu.Lock()
	b.fail = append(b.fail, reply{code, desc})
	b.mu.Unlock()
}

// Sent devolve e esquece o que chegou.
func (b *Bot) Sent() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.sent
	b.sent = nil
	return out
}

func (b *Bot) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	refuse := func(code int, desc string) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": code, "description": desc})
	}
	method, ok := strings.CutPrefix(r.URL.Path, "/bot"+Token+"/")
	if !ok {
		refuse(401, "Unauthorized")
		return
	}
	var in struct {
		Chat string `json:"chat_id"`
		Text string `json:"text"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	result := "true"
	switch method {
	case "getMe":
		result = `{"id":1,"is_bot":true,"username":"` + b.name + `"}`
	case "getUpdates":
		result = b.updates
	case "getChat":
		if in.Chat == "404" {
			refuse(400, "Bad Request: chat not found")
			return
		}
		result = `{"id":` + in.Chat + `,"type":"private","first_name":"Ana","last_name":"Souza"}`
	case "sendMessage":
		if len(b.fail) > 0 {
			f := b.fail[0]
			b.fail = b.fail[1:]
			refuse(f.code, f.desc)
			return
		}
		b.sent = append(b.sent, in.Chat+": "+in.Text)
	}
	_, _ = io.WriteString(w, `{"ok":true,"result":`+result+`}`)
}
