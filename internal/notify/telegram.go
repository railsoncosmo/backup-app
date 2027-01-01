// Package notify avisa o resultado dos backups pelo Telegram.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

const telegramAPI = "https://api.telegram.org"

var (
	reToken = regexp.MustCompile(`^\d{5,20}:[A-Za-z0-9_-]{30,100}$`)
	reChat  = regexp.MustCompile(`^(-?\d{1,20}|@[A-Za-z][A-Za-z0-9_]{3,31})$`)
)

// apiError é a recusa do Telegram, já em português.
type apiError struct {
	msg   string
	retry bool // passageira: vale tentar de novo
}

func (e *apiError) Error() string { return e.msg }

// Chat é uma conversa que pode receber os avisos.
type Chat struct{ ID, Name, Kind string }

type tgChat struct {
	ID        int64  `json:"id"`
	Type      string `json:"type"`
	Title     string `json:"title"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Username  string `json:"username"`
}

func (c tgChat) chat() Chat {
	name := c.Title
	if name == "" {
		name = strings.TrimSpace(c.FirstName + " " + c.LastName)
	}
	if name == "" {
		name = c.Username
	}
	kind := map[string]string{"private": "Conversa", "group": "Grupo", "supergroup": "Grupo", "channel": "Canal"}[c.Type]
	return Chat{ID: strconv.FormatInt(c.ID, 10), Name: name, Kind: kind}
}

type telegram struct{ base, token string }

func (t telegram) call(ctx context.Context, method string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.base+"/bot"+t.token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return errors.New("endereço do Telegram inválido") // o erro original traz o token
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		var u *url.Error // o texto completo traz o endereço, e nele o token
		if errors.As(err, &u) {
			err = u.Err
		}
		return &apiError{fmt.Sprintf("o painel não conseguiu falar com o Telegram: %v", err), true}
	}
	defer resp.Body.Close()
	var res struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&res); err != nil {
		return &apiError{fmt.Sprintf("resposta inesperada do Telegram (%d)", resp.StatusCode), true}
	}
	if !res.OK {
		return explain(resp.StatusCode, res.Description)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(res.Result, out)
}

func explain(status int, desc string) error {
	low := strings.ToLower(desc)
	switch {
	case status == 401 || status == 404:
		return &apiError{"o Telegram não reconheceu o token. Copie de novo no BotFather", false}
	case status == 403:
		return &apiError{"o bot foi bloqueado ou removido da conversa. Abra o bot e toque em Iniciar, ou coloque-o de volta no grupo", false}
	case strings.Contains(low, "chat not found"):
		return &apiError{"o Telegram não encontrou essa conversa. Abra o bot e toque em Iniciar", false}
	case strings.Contains(low, "upgraded to a supergroup"):
		return &apiError{"o grupo mudou de tipo no Telegram. Conecte a conversa de novo", false}
	case status == 409:
		return &apiError{"este bot já é usado por outro sistema. Crie um só para os avisos do painel", false}
	case status == 429 || status >= 500:
		return &apiError{fmt.Sprintf("o Telegram está ocupado (%d). Tente de novo em instantes", status), true}
	}
	return &apiError{"o Telegram recusou: " + desc, false}
}

func (t telegram) me(ctx context.Context) (string, error) {
	var out struct {
		Username string `json:"username"`
	}
	err := t.call(ctx, "getMe", struct{}{}, &out)
	return out.Username, err
}

func (t telegram) chat(ctx context.Context, id string) (Chat, error) {
	var out tgChat
	err := t.call(ctx, "getChat", map[string]any{"chat_id": id}, &out)
	return out.chat(), err
}

// chats lista quem falou com o bot nas últimas 24 horas, do mais recente ao mais antigo.
func (t telegram) chats(ctx context.Context) ([]Chat, error) {
	type msg struct {
		Chat tgChat `json:"chat"`
	}
	var ups []struct {
		Message *msg `json:"message"`
		Post    *msg `json:"channel_post"`
		Member  *struct {
			Chat tgChat `json:"chat"`
			New  struct {
				Status string `json:"status"`
			} `json:"new_chat_member"`
		} `json:"my_chat_member"`
	}
	if err := t.call(ctx, "getUpdates", map[string]any{"limit": 100, "allowed_updates": []string{"message", "channel_post", "my_chat_member"}}, &ups); err != nil {
		return nil, err
	}
	var out []Chat
	for _, u := range ups {
		var c Chat
		gone := false
		switch {
		case u.Message != nil:
			c = u.Message.Chat.chat()
		case u.Post != nil:
			c = u.Post.Chat.chat()
		case u.Member != nil:
			c, gone = u.Member.Chat.chat(), u.Member.New.Status == "left" || u.Member.New.Status == "kicked"
		default:
			continue
		}
		out = slices.DeleteFunc(out, func(x Chat) bool { return x.ID == c.ID })
		if !gone {
			out = append(out, c)
		}
	}
	slices.Reverse(out)
	return out, nil
}

const maxText = 4096 // limite do Telegram, em unidades UTF-16

// send manda texto puro: nada do que vier no erro de um backup vira formatação.
func (t telegram) send(ctx context.Context, chat, text string) error {
	if u := utf16.Encode([]rune(text)); len(u) > maxText {
		text = strings.TrimRight(string(utf16.Decode(u[:maxText-1])), "\uFFFD") + "…"
	}
	return t.call(ctx, "sendMessage", map[string]any{"chat_id": chat, "text": text, "link_preview_options": map[string]bool{"is_disabled": true}}, nil)
}
