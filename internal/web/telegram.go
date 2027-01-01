package web

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/railsoncosmo/hub-backup/internal/notify"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

// Webhook do Telegram: criar o bot, conectar a conversa e escrever as mensagens.

type telegramStep struct {
	Key, Label string
	Done, Open bool // Open: já dá para abrir
}

type telegramData struct {
	T        store.Telegram
	Step     string
	Steps    []telegramStep
	Vars     []notify.Var
	Messages []telegramMessage
	Flash    string // resultado da ação, com o tom de setFlash
	Searched bool
	Chats    []notify.Chat
}

type telegramMessage struct {
	Key, Title, Text, Default string
	On                        bool
	Problem                   string
	Sample                    string // JSON com os valores da prévia
	Preview                   string
}

func (s *Server) telegramPage(w http.ResponseWriter, r *http.Request) {
	s.telegramRender(w, r, r.URL.Query().Get("passo"), nil)
}

// telegramRender mostra um passo; vazio ou ainda fechado cai no primeiro que falta.
func (s *Server) telegramRender(w http.ResponseWriter, r *http.Request, step string, fill func(*telegramData)) {
	t, err := s.Store.GetTelegram(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	d := telegramData{T: t, Vars: notify.Vars()}
	bot, chat := len(t.Token) > 0, t.ChatID != ""
	d.Steps = []telegramStep{{"bot", "Criar o bot", bot, true}, {"conversa", "Conectar a conversa", chat, bot}, {"mensagens", "Mensagens", chat, chat}}
	d.Step = "bot"
	for _, x := range d.Steps {
		if x.Open {
			d.Step = x.Key
		}
	}
	for _, x := range d.Steps {
		if x.Key == step && x.Open {
			d.Step = step
		}
	}
	if fill != nil {
		fill(&d)
	}
	message := func(key, title, text, def string, on, success bool) telegramMessage {
		vals := notify.SamplesFor(success)
		for k, v := range vals {
			if v == "" {
				vals[k] = "—"
			}
		}
		sample, _ := json.Marshal(vals)
		m := telegramMessage{Key: key, Title: title, Text: text, Default: def, On: on, Sample: string(sample), Preview: notify.Render(text, vals)}
		if d.Step == "mensagens" {
			m.Problem = notify.Check(text)
		}
		return m
	}
	d.Messages = []telegramMessage{
		message("success", "Backup concluído", d.T.Success, notify.DefaultSuccess, d.T.OnSuccess, true),
		message("failure", "Falha no backup", d.T.Failure, notify.DefaultFailure, d.T.OnFailure, false),
	}
	s.render(w, r, "telegram", page{Title: "Webhook do Telegram", Flash: d.Flash, Data: d})
}

// sentence põe maiúscula e ponto num erro para mostrar na tela.
func sentence(err error) string {
	r := []rune(strings.TrimSuffix(err.Error(), "."))
	return strings.ToUpper(string(r[:1])) + string(r[1:]) + "."
}

func (s *Server) telegramBot(w http.ResponseWriter, r *http.Request) {
	if err := s.Notify.SetBot(r.Context(), r.PostFormValue("token")); err != nil {
		s.telegramRender(w, r, "bot", func(d *telegramData) { d.Flash = "⚠ " + sentence(err) })
		return
	}
	http.Redirect(w, r, "/profile/telegram?passo=conversa", http.StatusSeeOther)
}

func (s *Server) telegramFind(w http.ResponseWriter, r *http.Request) {
	chats, err := s.Notify.Chats(r.Context())
	s.telegramRender(w, r, "conversa", func(d *telegramData) {
		d.Chats, d.Searched = chats, err == nil
		if err != nil {
			d.Flash = "⚠ " + sentence(err)
		}
	})
}

func (s *Server) telegramChat(w http.ResponseWriter, r *http.Request) {
	if err := s.Notify.SetChat(r.Context(), r.PostFormValue("chat")); err != nil {
		s.telegramRender(w, r, "conversa", func(d *telegramData) { d.Flash = "⚠ " + sentence(err) })
		return
	}
	setFlash(w, "✔ Conversa conectada. Os avisos já estão ativos.")
	http.Redirect(w, r, "/profile/telegram?passo=mensagens", http.StatusSeeOther)
}

func (s *Server) telegramMessages(w http.ResponseWriter, r *http.Request) {
	t, err := s.Store.GetTelegram(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	if t.ChatID == "" {
		http.Redirect(w, r, "/profile/telegram", http.StatusSeeOther)
		return
	}
	text := func(k string) string { return strings.TrimSpace(strings.ReplaceAll(r.PostFormValue(k), "\r\n", "\n")) }
	t.Success, t.Failure = text("success"), text("failure")
	t.OnSuccess, t.OnFailure = r.PostFormValue("on_success") != "", r.PostFormValue("on_failure") != ""
	again := func(msg string) { // devolve o que foi digitado
		s.telegramRender(w, r, "mensagens", func(d *telegramData) { d.T, d.Flash = t, msg })
	}
	if test := r.PostFormValue("test"); test != "" {
		tpl := t.Failure
		if test == "success" {
			tpl = t.Success
		}
		if notify.Check(tpl) != "" {
			again("⚠ Corrija a mensagem antes de enviar o teste.")
		} else if err := s.Notify.Test(r.Context(), tpl, test == "success"); err != nil {
			again("⚠ O teste não chegou. " + sentence(err))
		} else {
			again("Teste enviado para " + t.ChatName + ". As alterações ainda não foram salvas.")
		}
		return
	}
	if notify.Check(t.Success) != "" || notify.Check(t.Failure) != "" {
		again("⚠ Nada foi salvo. Corrija a mensagem marcada.")
		return
	}
	if err := s.Store.SaveTelegram(r.Context(), t); err != nil {
		s.fail(w, err)
		return
	}
	setFlash(w, "✔ Webhook do Telegram salvo.")
	http.Redirect(w, r, "/profile", http.StatusSeeOther)
}

func (s *Server) telegramDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.DeleteTelegram(r.Context()); err != nil {
		s.fail(w, err)
		return
	}
	setFlash(w, "✔ Telegram desconectado.")
	http.Redirect(w, r, "/profile", http.StatusSeeOther)
}
