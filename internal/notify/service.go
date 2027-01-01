package notify

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/secret"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

var ErrNotReady = errors.New("o Telegram ainda não está conectado")

// Service guarda a configuração e envia os avisos.
type Service struct {
	Store    *store.Store
	Box      *secret.Box
	Location *time.Location
	Host     string             // nome da máquina do painel
	Bytes    func(int64) string // como escrever tamanhos
	API      string             // vazio = o Telegram; os testes trocam

	Backoff time.Duration // espera entre as tentativas; zero = 3 s
}

func (s *Service) client(token string) telegram {
	base := s.API
	if base == "" {
		base = telegramAPI
	}
	return telegram{base, token}
}

func (s *Service) open(t store.Telegram) (telegram, error) {
	if len(t.Token) == 0 {
		return telegram{}, ErrNotReady
	}
	token, err := s.Box.Open(t.Token)
	return s.client(string(token)), err
}

// Active diz se há avisos ligados e conectados.
func Active(t store.Telegram) bool { return t.ChatID != "" && (t.OnSuccess || t.OnFailure) }

// SetBot confere o token no Telegram e o guarda. Outro bot precisa de outra conversa.
func (s *Service) SetBot(ctx context.Context, token string) error {
	token = strings.TrimSpace(token)
	if !reToken.MatchString(token) {
		return errors.New("isso não parece um token. Ele tem números, dois-pontos e um código longo")
	}
	bot, err := s.client(token).me(ctx)
	if err != nil {
		return err
	}
	t, err := s.Store.GetTelegram(ctx)
	if err != nil {
		return err
	}
	if len(t.Token) == 0 {
		t = store.Telegram{OnSuccess: true, OnFailure: true, Success: DefaultSuccess, Failure: DefaultFailure}
	}
	if t.Bot != bot {
		t.Bot, t.ChatID, t.ChatName = bot, "", ""
	}
	t.LastError = ""
	if t.Token, err = s.Box.Seal([]byte(token)); err != nil {
		return err
	}
	return s.Store.SaveTelegram(ctx, t)
}

// Chats procura as conversas em que alguém já falou com o bot.
func (s *Service) Chats(ctx context.Context) ([]Chat, error) {
	t, err := s.Store.GetTelegram(ctx)
	if err != nil {
		return nil, err
	}
	c, err := s.open(t)
	if err != nil {
		return nil, err
	}
	return c.chats(ctx)
}

// SetChat conecta a conversa; só guarda depois que uma mensagem chega lá.
func (s *Service) SetChat(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if !reChat.MatchString(id) {
		return errors.New("escolha uma conversa ou informe o ID dela, que é um número")
	}
	t, err := s.Store.GetTelegram(ctx)
	if err != nil {
		return err
	}
	c, err := s.open(t)
	if err != nil {
		return err
	}
	chat, err := c.chat(ctx, id)
	if err != nil {
		return err
	}
	if err := c.send(ctx, id, "🔔 Tudo certo: os avisos dos seus backups vão chegar aqui."); err != nil {
		return err
	}
	t.ChatID, t.ChatName, t.LastError = id, chat.Name, ""
	return s.Store.SaveTelegram(ctx, t)
}

// Test envia um modelo preenchido com valores de exemplo.
func (s *Service) Test(ctx context.Context, tpl string, success bool) error {
	t, err := s.Store.GetTelegram(ctx)
	if err != nil {
		return err
	}
	if t.ChatID == "" {
		return ErrNotReady
	}
	c, err := s.open(t)
	if err != nil {
		return err
	}
	if err := c.send(ctx, t.ChatID, "[Teste]\n"+Render(tpl, SamplesFor(success))); err != nil {
		return err
	}
	return s.Store.SetTelegramError(ctx, "")
}

// SamplesFor ajusta os exemplos ao resultado da mensagem.
func SamplesFor(success bool) map[string]string {
	v := Samples()
	if success {
		v["erro"] = ""
	} else {
		v["status"], v["arquivo"], v["tamanho"] = "Falha", "", ""
	}
	return v
}

// Finished avisa o resultado de uma execução. O que o próprio usuário cancelou não gera aviso.
func (s *Service) Finished(ctx context.Context, runID int64) error {
	t, err := s.Store.GetTelegram(ctx)
	if err != nil || !Active(t) {
		return err
	}
	run, err := s.Store.GetRun(ctx, runID)
	if err != nil {
		return err
	}
	ok, warning := run.Status == store.StatusSuccess, run.Warning()
	tpl := t.Failure
	switch {
	case ok && t.OnSuccess:
		tpl = t.Success
	case ok && warning != "": // só falhas ligadas, mas isto precisa ser visto
		return s.deliver(ctx, t, "⚠️ Confira o backup "+run.JobName+"\n\n"+cut(warning))
	case ok || !t.OnFailure:
		return nil
	}
	text := Render(tpl, s.values(ctx, run))
	if warning != "" {
		text += "\n\n⚠️ " + cut(warning)
	}
	return s.deliver(ctx, t, text)
}

// Alert avisa de um problema que não é o resultado do backup, como um container
// que não voltou a rodar.
func (s *Service) Alert(ctx context.Context, job, msg string) error {
	t, err := s.Store.GetTelegram(ctx)
	if err != nil || !Active(t) {
		return err
	}
	return s.deliver(ctx, t, "⚠️ Atenção no backup "+job+"\n\n"+cut(msg))
}

func cut(msg string) string {
	const limit = 700
	if r := []rune(msg); len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return msg
}

func (s *Service) values(ctx context.Context, run store.Run) map[string]string {
	server := run.Server
	if server == "" {
		server = s.Host
	}
	v := map[string]string{
		"backup": run.JobName, "servidor": server, "arquivo": run.File, "erro": cut(run.Error), "execucao": strconv.FormatInt(run.ID, 10),
		"status":  map[string]string{store.StatusSuccess: "Sucesso", store.StatusFailed: "Falha", store.StatusInterrupted: "Interrompido"}[run.Status],
		"duracao": duration(run.Duration()), "inicio": run.StartedAt.In(s.Location).Format("02/01/2006 15:04"), "fim": "", "tamanho": "", "tipo": "", "conexao": "",
	}
	if run.FinishedAt.Valid {
		v["fim"] = run.FinishedAt.Time.In(s.Location).Format("02/01/2006 15:04")
	}
	if run.BytesAdded > 0 {
		v["tamanho"] = s.Bytes(run.BytesAdded)
	}
	dest := run.DestinationID
	if run.JobID.Valid {
		if job, err := s.Store.GetJob(ctx, run.JobID.Int64); err == nil {
			v["tipo"] = map[string]string{store.TypeVolume: "Volume", store.TypePostgres: "PostgreSQL", store.TypeMySQL: "MySQL/MariaDB", store.TypeMongo: "MongoDB"}[job.Type]
			if dest == 0 {
				dest = job.DestinationID
			}
		}
	}
	if d, err := s.Store.GetDestination(ctx, dest); err == nil {
		v["conexao"] = d.Name
	}
	return v
}

// deliver tenta até 3 vezes quando a falha é passageira e guarda o resultado, que
// aparece no perfil.
func (s *Service) deliver(ctx context.Context, t store.Telegram, text string) error {
	c, err := s.open(t)
	wait := s.Backoff
	if wait == 0 {
		wait = 3 * time.Second
	}
	for i := 0; err == nil; i++ {
		err = c.send(ctx, t.ChatID, text)
		var api *apiError
		if err == nil || i == 2 || !errors.As(err, &api) || !api.retry {
			break
		}
		select {
		case <-time.After(wait):
			err = nil
		case <-ctx.Done():
		}
		wait *= 2
	}
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	if msg != t.LastError {
		_ = s.Store.SetTelegramError(context.WithoutCancel(ctx), msg)
	}
	return err
}
