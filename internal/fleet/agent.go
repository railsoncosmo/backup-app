package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/railsoncosmo/hub-backup/internal/engine"
	"github.com/railsoncosmo/hub-backup/internal/source"
)

// Identity é o que o agente guarda no servidor dele (arquivo 600).
type Identity struct {
	Panel string `json:"panel"`
	Name  string `json:"name"`
	Token string `json:"token"`
}

func identityPath(dir string) string { return filepath.Join(dir, "agent.json") }

func LoadIdentity(dir string) (Identity, error) {
	var id Identity
	b, err := os.ReadFile(identityPath(dir))
	if err != nil {
		return id, err
	}
	return id, json.Unmarshal(b, &id)
}

// CheckPanelURL exige HTTPS: por esta conexão passam os dados copiados. A exceção é a própria máquina, que serve para testes e túneis SSH.
func CheckPanelURL(raw string, allowHTTP bool) (string, error) {
	u, err := url.Parse(strings.TrimRight(raw, "/"))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" {
		return "", fmt.Errorf("endereço do painel inválido: %q", raw)
	}
	ip := net.ParseIP(u.Hostname())
	local := u.Hostname() == "localhost" || ip != nil && ip.IsLoopback()
	switch {
	case u.Scheme == "https", u.Scheme == "http" && (local || allowHTTP):
		return u.String(), nil
	case u.Scheme == "http":
		return "", errors.New("o endereço do painel precisa começar com https://, porque os dados dos backups passam por ele")
	}
	return "", fmt.Errorf("endereço do painel inválido: %q", raw)
}

// Enroll troca o código de uso único por uma identidade e a grava em dir.
func Enroll(ctx context.Context, panel, code, dir string) (Identity, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, panel+"/agent/enroll", bytes.NewReader(encode(EnrollRequest{Code: code})))
	if err != nil {
		return Identity{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return Identity{}, fmt.Errorf("não foi possível chegar ao painel: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	var out EnrollReply
	if resp.StatusCode != http.StatusOK {
		return Identity{}, fmt.Errorf("o painel recusou (%d): %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if json.Unmarshal(b, &out) != nil || out.Token == "" {
		return Identity{}, errors.New("resposta inesperada: confira o endereço do painel")
	}
	id := Identity{Panel: panel, Name: out.Name, Token: out.Token}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return id, err
	}
	tmp := identityPath(dir) + ".novo"
	if err := os.WriteFile(tmp, encode(id), 0o600); err != nil {
		return id, err
	}
	return id, os.Rename(tmp, identityPath(dir))
}

// Host é o acesso aos containers desta máquina (ver executor.Client).
type Host interface {
	ListContainers(context.Context) ([]source.Container, error)
	Inspect(ctx context.Context, name string) (*source.Details, error)
	Usage(ctx context.Context, name string) (*source.Usage, error)
	WatchContainers(ctx context.Context, onChange func())
	Copy(context.Context, engine.Task, engine.Hooks, engine.Sink) (*engine.Summary, error)
}

// Agent atende o painel a partir de outro servidor.
type Agent struct {
	Identity
	Host Host
	Info func(context.Context) Info

	mu    sync.Mutex
	ws    *websocket.Conn
	tasks map[string]*agentTask
	wg    sync.WaitGroup
}

type agentTask struct {
	cancel context.CancelFunc
	result *msg // pronto, mas ainda não confirmado pelo painel
}

const (
	minRetry = 2 * time.Second
	maxRetry = time.Minute
)

// Run mantém a conexão até ctx acabar. No fim, cancela os backups e espera a
// parada deles, ainda conectado, para o painel saber o que houve.
func (a *Agent) Run(ctx context.Context) {
	a.tasks = map[string]*agentTask{}
	link, unlink := context.WithCancel(context.Background())
	defer unlink()
	go func() {
		<-ctx.Done()
		a.mu.Lock()
		for _, t := range a.tasks {
			t.cancel()
		}
		a.mu.Unlock()
		a.wg.Wait()
		unlink()
	}()
	go a.Host.WatchContainers(link, func() { a.send(msg{T: "changed"}) })

	wait := minRetry
	for link.Err() == nil {
		began := time.Now()
		err := a.session(ctx, link)
		if link.Err() != nil {
			return
		}
		if time.Since(began) > maxRetry {
			wait = minRetry
		}
		log.Printf("sem conexão com o painel: %v. Nova tentativa em %s", err, wait)
		select {
		case <-link.Done():
		case <-time.After(wait):
		}
		wait = min(wait*2, maxRetry)
	}
}

func (a *Agent) session(ctx, link context.Context) error {
	dctx, cancel := context.WithTimeout(link, 30*time.Second)
	defer cancel()
	ws, resp, err := websocket.Dial(dctx, a.Panel+"/agent/ws", &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + a.Token}}})
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			a.mu.Lock()
			for _, t := range a.tasks { // o painel não vai mais receber nada
				t.cancel()
			}
			a.mu.Unlock()
			return errors.New("o acesso deste servidor foi revogado; gere um novo comando no painel")
		}
		return err
	}
	defer ws.CloseNow()
	ws.SetReadLimit(maxMessage)

	hi := hello{Protocol: protocol, Info: a.Info(dctx)}
	a.mu.Lock()
	for id := range a.tasks {
		hi.Tasks = append(hi.Tasks, id)
	}
	a.mu.Unlock()
	if err := ws.Write(dctx, websocket.MessageText, encode(msg{T: "hello", Data: encode(hi)})); err != nil {
		return err
	}
	a.mu.Lock()
	a.ws = ws
	var ready []msg
	for _, t := range a.tasks {
		if t.result != nil {
			ready = append(ready, *t.result)
		}
	}
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.ws = nil
		a.mu.Unlock()
	}()
	for _, m := range ready {
		a.send(m)
	}
	log.Printf("conectado ao painel como %s", a.Name)

	sctx, stop := context.WithCancel(link)
	defer stop()
	go func() {
		for {
			select {
			case <-sctx.Done():
				return
			case <-time.After(pingEvery):
			}
			pctx, cancel := context.WithTimeout(sctx, sendTimeout)
			err := ws.Ping(pctx)
			cancel()
			if err != nil {
				ws.CloseNow()
				return
			}
		}
	}()
	for {
		_, b, err := ws.Read(sctx)
		if err != nil {
			return err
		}
		var m msg
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		switch m.T {
		case "call":
			if m.Op == opBackup {
				a.backup(ctx, m)
			} else {
				go a.query(sctx, m)
			}
		case "cancel":
			a.mu.Lock()
			if t := a.tasks[m.ID]; t != nil {
				t.cancel()
			}
			a.mu.Unlock()
		case "ack":
			a.mu.Lock()
			if t := a.tasks[m.ID]; t != nil && t.result != nil {
				delete(a.tasks, m.ID)
			}
			a.mu.Unlock()
		}
	}
}

func (a *Agent) send(m msg) {
	a.mu.Lock()
	ws := a.ws
	a.mu.Unlock()
	if ws == nil {
		return // andamento e log se perdem; o resultado é reenviado ao reconectar
	}
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	_ = ws.Write(ctx, websocket.MessageText, encode(m))
}

func (a *Agent) query(ctx context.Context, m msg) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var name string
	_ = json.Unmarshal(m.Data, &name)
	var out any
	var err error
	switch m.Op {
	case opContainers:
		out, err = a.Host.ListContainers(ctx)
	case opInspect:
		out, err = a.Host.Inspect(ctx, name)
	case opUsage:
		u, uerr := a.Host.Usage(ctx, name)
		if err = uerr; err == nil {
			out = usageWire{Usage: *u, Written: u.Written, Total: u.Total}
		}
	default:
		err = fmt.Errorf("operação desconhecida: %q", m.Op)
	}
	r := msg{T: "reply", ID: m.ID}
	if err != nil {
		r.Err = err.Error()
	} else {
		r.Data = encode(out)
	}
	a.send(r)
}

func (a *Agent) backup(ctx context.Context, m msg) {
	var in work
	if err := json.Unmarshal(m.Data, &in); err != nil {
		a.send(msg{T: "reply", ID: m.ID, Err: "tarefa ilegível: " + err.Error()})
		return
	}
	work := engine.Task{Type: in.Type, Spec: in.Spec}
	tctx, cancel := context.WithCancel(ctx)
	t := &agentTask{cancel: cancel}
	a.mu.Lock()
	if a.tasks[m.ID] != nil {
		a.mu.Unlock()
		cancel()
		return
	}
	a.tasks[m.ID] = t
	a.wg.Add(1)
	a.mu.Unlock()
	log.Printf("backup iniciado (%s)", work.Type)
	go func() {
		defer a.wg.Done()
		defer cancel()
		sum, err := a.Host.Copy(tctx, work, engine.Hooks{
			Progress: func(read int64) { a.send(msg{T: "progress", ID: m.ID, Data: encode(read)}) },
			Log:      func(level, text string) { a.send(msg{T: "log", ID: m.ID, Level: level, Text: text}) },
			Alert:    func(text string) { a.send(msg{T: "alert", ID: m.ID, Text: text}) },
		}, a.sender(in.Pass))
		r := msg{T: "reply", ID: m.ID, Data: encode(sum), Partial: errors.Is(err, engine.ErrPartial)}
		if err != nil {
			r.Err = err.Error()
			log.Printf("backup terminou com erro (%s): %v", work.Type, err)
		} else {
			log.Printf("backup concluído (%s)", work.Type)
		}
		a.mu.Lock()
		t.result = &r
		a.mu.Unlock()
		a.send(r)
	}()
}
