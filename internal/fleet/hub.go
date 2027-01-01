package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/railsoncosmo/hub-backup/internal/auth"
	"github.com/railsoncosmo/hub-backup/internal/engine"
	"github.com/railsoncosmo/hub-backup/internal/events"
	"github.com/railsoncosmo/hub-backup/internal/source"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

const (
	pingEvery   = 20 * time.Second
	sendTimeout = 10 * time.Second

	// O que um servidor pode escrever no painel em cada backup.
	maxLogLines = 1000
	maxLogBytes = 1 << 20
	maxAlerts   = 20
)

// Hub é o lado do painel. Um *Hub nil é válido: nenhum servidor conectado.
type Hub struct {
	Store  *store.Store
	Events *events.Hub

	StartWait time.Duration // quanto esperar um servidor voltar antes de começar um backup
	LostWait  time.Duration // idem, se a conexão cair no meio: o agente continua copiando
	Poll      time.Duration
	MaxUpload int64 // maior arquivo aceito, em bytes; 0 = sem limite

	mu      sync.Mutex
	conns   map[string]*conn   // por nome do servidor
	uploads map[string]*upload // por resumo do passe
	tasks   map[string]*task
}

func NewHub(st *store.Store, ev *events.Hub) *Hub {
	return &Hub{Store: st, Events: ev, StartWait: 2 * time.Minute, LostWait: 10 * time.Minute, Poll: 3 * time.Second,
		conns: map[string]*conn{}, tasks: map[string]*task{}, uploads: map[string]*upload{}}
}

type conn struct {
	ws     *websocket.Conn
	server string
	info   Info
	known  []string // tarefas que o agente tinha ao se conectar
	closed chan struct{}

	mu      sync.Mutex
	calls   map[string]chan msg
	changed bool // já há um aviso de mudança a caminho
}

type task struct {
	server string
	hooks  engine.Hooks
	done   chan msg

	lines, bytes, alerts int // já recebidos; protegidos por Hub.mu
	shown                time.Time
}

func (c *conn) send(m msg) error {
	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	return c.ws.Write(ctx, websocket.MessageText, encode(m))
}

func (h *Hub) conn(server string) *conn {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.conns[server]
}

func (h *Hub) Online(server string) bool { return h.conn(server) != nil }

// Kick derruba a conexão de um servidor, se houver.
func (h *Hub) Kick(server string) {
	h.closeUploads(server)
	if c := h.conn(server); c != nil {
		h.mu.Lock()
		if h.conns[server] == c {
			delete(h.conns, server) // já não atende, mesmo que demore a fechar
		}
		h.mu.Unlock()
		go c.ws.Close(websocket.StatusPolicyViolation, "acesso encerrado no painel")
	}
}

// ServeHTTP recebe a conexão de um agente, identificado pelo token dele.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		http.Error(w, "identificação ausente", http.StatusUnauthorized)
		return
	}
	srv, err := h.Store.ServerByToken(r.Context(), auth.Digest(token))
	if err != nil {
		http.Error(w, "acesso negado", http.StatusUnauthorized)
		return
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(maxMessage)

	hctx, cancel := context.WithTimeout(r.Context(), sendTimeout)
	_, b, err := ws.Read(hctx)
	cancel()
	var first msg
	var hi hello
	if err != nil || json.Unmarshal(b, &first) != nil || first.T != "hello" || json.Unmarshal(first.Data, &hi) != nil {
		return
	}
	if hi.Protocol != protocol {
		log.Printf("servidor %s: agente de outra versão; instale de novo com o comando do painel", srv.Name)
		ws.Close(websocket.StatusPolicyViolation, "versão diferente do painel: instale o agente de novo")
		return
	}

	c := &conn{ws: ws, server: srv.Name, info: hi.Info.short(), known: hi.Tasks, closed: make(chan struct{}), calls: map[string]chan msg{}}
	h.mu.Lock()
	old := h.conns[c.server]
	h.conns[c.server] = c
	var orphans []string // o painel reiniciou: ninguém mais espera por estes backups
	for _, id := range hi.Tasks {
		if t := h.tasks[id]; t == nil || t.server != c.server {
			orphans = append(orphans, id)
		}
	}
	h.mu.Unlock()
	if old != nil {
		old.ws.CloseNow()
	}
	// O token pode ter sido trocado entre a conferência e o registro acima.
	if now, err := h.Store.ServerByToken(r.Context(), auth.Digest(token)); err != nil || now.Name != c.server {
		h.drop(c)
		return
	}
	for _, id := range orphans {
		_ = c.send(msg{T: "cancel", ID: id})
	}
	h.seen(c)
	log.Printf("servidor %s conectado", c.server)
	defer func() {
		h.drop(c)
		h.seen(c)
		log.Printf("servidor %s desconectado", c.server)
	}()

	go h.keepAlive(c)
	for {
		_, b, err := ws.Read(r.Context())
		if err != nil {
			return
		}
		var m msg
		if json.Unmarshal(b, &m) == nil {
			h.receive(c, m)
		}
	}
}

func (h *Hub) drop(c *conn) {
	h.mu.Lock()
	if h.conns[c.server] == c {
		delete(h.conns, c.server)
	}
	h.mu.Unlock()
	close(c.closed)
}

func (h *Hub) seen(c *conn) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = h.Store.TouchServer(ctx, c.server, string(encode(c.info)))
	h.Events.Publish(events.Event{Type: events.TypeServer})
}

// keepAlive percebe quem sumiu sem se despedir.
func (h *Hub) keepAlive(c *conn) {
	t := time.NewTicker(pingEvery)
	defer t.Stop()
	for {
		select {
		case <-c.closed:
			return
		case <-t.C:
			ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
			err := c.ws.Ping(ctx)
			cancel()
			if err != nil {
				c.ws.CloseNow()
				return
			}
		}
	}
}

// receive trata uma mensagem. Um servidor só alcança as próprias tarefas.
func (h *Hub) receive(c *conn, m msg) {
	if m.T == "changed" {
		c.mu.Lock()
		defer c.mu.Unlock()
		if !c.changed { // junta os avisos: cada um faz as telas abertas se atualizarem
			c.changed = true
			time.AfterFunc(time.Second, func() {
				c.mu.Lock()
				c.changed = false
				c.mu.Unlock()
				h.Events.Publish(events.Event{Type: events.TypeContainer})
			})
		}
		return
	}
	c.mu.Lock()
	call := c.calls[m.ID]
	delete(c.calls, m.ID)
	c.mu.Unlock()
	if call != nil {
		call <- m
		return
	}
	h.mu.Lock()
	t := h.tasks[m.ID]
	h.mu.Unlock()
	if m.T == "reply" {
		_ = c.send(msg{T: "ack", ID: m.ID})
	}
	if t == nil || t.server != c.server {
		return
	}
	m.Text = m.Text[:min(len(m.Text), 16<<10)]
	switch m.T {
	case "progress":
		var read int64
		h.mu.Lock()
		soon := time.Since(t.shown) < time.Second // o agente envia a cada 2 s
		if !soon {
			t.shown = time.Now()
		}
		h.mu.Unlock()
		if !soon && json.Unmarshal(m.Data, &read) == nil {
			t.hooks.Progress(max(read, 0))
		}
	case "log":
		if !h.accept(t, len(m.Text)) {
			return
		}
		if !slices.Contains([]string{"info", "aviso", "erro"}, m.Level) {
			m.Level = "info"
		}
		t.hooks.Log(m.Level, strings.ToValidUTF8(m.Text, ""))
	case "alert":
		h.mu.Lock()
		t.alerts++
		over := t.alerts > maxAlerts
		h.mu.Unlock()
		if over {
			return
		}
		t.hooks.Alert(strings.ToValidUTF8(m.Text, ""))
	case "reply":
		select {
		case t.done <- m:
		default: // repetida
		}
	}
}

// accept conta mais uma linha de log e diz se ela ainda cabe.
func (h *Hub) accept(t *task, size int) bool {
	h.mu.Lock()
	before := t.lines <= maxLogLines && t.bytes <= maxLogBytes
	t.lines++
	t.bytes += size
	ok := t.lines <= maxLogLines && t.bytes <= maxLogBytes
	h.mu.Unlock()
	if before && !ok {
		t.hooks.Log("aviso", "o servidor enviou mensagens demais; as próximas desta execução não serão guardadas")
	}
	return ok
}

// call faz uma pergunta rápida ao agente.
func (h *Hub) call(ctx context.Context, server, op string, in, out any) error {
	c := h.conn(server)
	if c == nil {
		return fmt.Errorf("o servidor %s está fora do ar: %w", server, ErrOffline)
	}
	id, ch := auth.NewToken(), make(chan msg, 1)
	c.mu.Lock()
	c.calls[id] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.calls, id)
		c.mu.Unlock()
	}()
	if err := c.send(msg{T: "call", ID: id, Op: op, Data: encode(in)}); err != nil {
		return fmt.Errorf("falando com o servidor %s: %w", server, err)
	}
	select {
	case m := <-ch:
		if m.Err != "" {
			return errors.New(m.Err)
		}
		return json.Unmarshal(m.Data, out)
	case <-c.closed:
		return fmt.Errorf("o servidor %s saiu do ar: %w", server, ErrOffline)
	case <-ctx.Done():
		return fmt.Errorf("o servidor %s demorou para responder: %w", server, ctx.Err())
	}
}

// Machine é um servidor remoto, com as mesmas consultas do Docker local.
type Machine struct {
	hub  *Hub
	name string
}

func (h *Hub) Machine(name string) Machine { return Machine{h, name} }

func (m Machine) ListContainers(ctx context.Context) (out []source.Container, err error) {
	return out, m.hub.call(ctx, m.name, opContainers, nil, &out)
}

func (m Machine) Inspect(ctx context.Context, name string) (*source.Details, error) {
	var d source.Details
	if err := m.hub.call(ctx, m.name, opInspect, name, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

func (m Machine) Usage(ctx context.Context, name string) (*source.Usage, error) {
	var u usageWire
	if err := m.hub.call(ctx, m.name, opUsage, name, &u); err != nil {
		return nil, err
	}
	u.Usage.Written, u.Usage.Total = u.Written, u.Total
	return &u.Usage, nil
}

// Copy faz um backup no servidor. Se a conexão cair no meio, o agente continua
// tentando e entrega o resultado quando voltar. O arquivo chega por ServeUpload.
func (h *Hub) Copy(ctx context.Context, server string, job engine.Task, hooks engine.Hooks, sink engine.Sink) (*engine.Summary, error) {
	id, t := auth.NewToken(), &task{server: server, hooks: hooks, done: make(chan msg, 1)}
	c, err := h.wait(ctx, server)
	if err != nil {
		return nil, err
	}
	pass, up, end := h.expect(ctx, server, sink)
	defer end()
	h.mu.Lock()
	h.tasks[id] = t
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.tasks, id)
		h.mu.Unlock()
	}()
	if err := c.send(msg{T: "call", ID: id, Op: opBackup, Data: encode(work{job.Type, job.Spec, pass})}); err != nil {
		return nil, errLost
	}

	stop := ctx.Done()
	var giveUp <-chan time.Time
	var lost time.Time
	tick := time.NewTicker(h.Poll)
	defer tick.Stop()
	for {
		select {
		case m := <-t.done:
			if m.Err != "" && !m.Partial {
				if err := up.refused(); err != nil {
					return nil, err // o agente só sabe que o painel não aceitou
				}
				return nil, errors.New(m.Err)
			}
			var sum *engine.Summary
			_ = json.Unmarshal(m.Data, &sum)
			got, err := up.check(sum)
			if err == nil && m.Partial {
				err = engine.ErrPartial
			}
			return got, err
		case <-up.cut:
			return nil, errors.New("o acesso deste servidor foi revogado durante o backup")
		case <-stop:
			stop = nil
			// espera a parada: os containers parados são religados
			giveUp = time.After(2 * time.Minute)
			if now := h.conn(server); now == nil || now.send(msg{T: "cancel", ID: id}) != nil {
				return nil, ctx.Err() // quando ele voltar, o painel manda parar
			}
		case <-giveUp:
			return nil, ctx.Err()
		case <-tick.C:
			now := h.conn(server)
			switch {
			case now == nil && lost.IsZero():
				lost = time.Now()
				hooks.Log("aviso", "a conexão com o servidor caiu; o backup continua lá, esperando ele voltar")
			case now == nil && time.Since(lost) > h.LostWait:
				return nil, errLost
			case now != nil && now != c && !slices.Contains(now.known, id):
				return nil, errLost // o agente reiniciou
			case now != nil && !lost.IsZero():
				lost = time.Time{}
				hooks.Log("info", "o servidor voltou")
			}
		}
	}
}

func (h *Hub) wait(ctx context.Context, server string) (*conn, error) {
	limit := time.After(h.StartWait)
	for {
		if c := h.conn(server); c != nil {
			return c, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-limit:
			return nil, fmt.Errorf("o servidor %s está fora do ar: %w", server, ErrOffline)
		case <-time.After(min(h.Poll, time.Second)):
		}
	}
}
