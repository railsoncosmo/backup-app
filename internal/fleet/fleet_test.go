package fleet

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/auth"
	"github.com/railsoncosmo/hub-backup/internal/engine"
	"github.com/railsoncosmo/hub-backup/internal/events"
	"github.com/railsoncosmo/hub-backup/internal/executor"
	"github.com/railsoncosmo/hub-backup/internal/source"
	"github.com/railsoncosmo/hub-backup/internal/store"
	"github.com/railsoncosmo/hub-backup/internal/vault/vaulttest"
)

type bed struct {
	hub   *Hub
	st    *store.Store
	srv   *httptest.Server
	dir   string
	token string

	mu   sync.Mutex
	got  string // o que o painel recebeu inteiro
	fail error  // a conta recusa
	*vaulttest.Account
}

func setup(t *testing.T) *bed {
	t.Helper()
	b := &bed{dir: t.TempDir(), token: auth.NewToken(), Account: vaulttest.New(t)}
	t.Setenv("ESPERA", filepath.Join(b.dir, "solta")) // o dump só termina quando este arquivo existir
	var err error
	if b.st, err = store.Open(filepath.Join(b.dir, "b.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.st.Close() })
	b.enroll(t, "vps-loja", b.token)
	b.hub = NewHub(b.st, events.NewHub())
	b.hub.Poll, b.hub.StartWait, b.hub.LostWait = 30*time.Millisecond, 200*time.Millisecond, 10*time.Second
	mux := http.NewServeMux()
	mux.Handle("/", b.hub)
	mux.HandleFunc(UploadPath, b.hub.ServeUpload)
	b.srv = httptest.NewServer(mux)
	t.Cleanup(b.srv.Close)
	return b
}

func (b *bed) enroll(t *testing.T, name, token string) {
	t.Helper()
	ctx, code := context.Background(), auth.NewToken()
	if err := b.st.CreateServer(ctx, name); err != nil {
		t.Fatal(err)
	}
	if err := b.st.SetServerCode(ctx, name, code, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got, err := b.st.EnrollServer(ctx, code, auth.Digest(token), time.Now()); err != nil || got != name {
		t.Fatalf("cadastro: %q %v", got, err)
	}
	if _, err := b.st.EnrollServer(ctx, code, "outro", time.Now()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("o código valeu duas vezes: %v", err)
	}
}

// executorFor liga um executor de verdade, como nos servidores.
func (b *bed) executorFor(t *testing.T) executor.Client {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ex") // o caminho de um socket tem limite de tamanho
	if err != nil {
		t.Fatal(err)
	}
	c := executor.Client{Socket: filepath.Join(dir, "s")}
	l, err := executor.Listen(c.Socket)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = (&executor.Server{Engine: engine.Engine{Docker: source.Docker{Bin: b.Bin}, Image: "r"}}).Serve(ctx, l)
		close(done)
	}()
	t.Cleanup(func() { cancel(); <-done; os.RemoveAll(dir) })
	return c
}

// agent liga um agente e devolve como desligá-lo (espera a saída dele).
func (b *bed) agent(t *testing.T, name, token string) func() {
	t.Helper()
	a := &Agent{Identity: Identity{Panel: b.srv.URL, Name: name, Token: token},
		Host: b.executorFor(t),
		Info: func(context.Context) Info { return Info{Hostname: "h"} }}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	stop := sync.OnceFunc(func() { cancel(); <-done })
	t.Cleanup(stop)
	return stop
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("não aconteceu: %s", what)
}

type outcome struct {
	sum *engine.Summary
	err error
}

func (b *bed) copy(ctx context.Context) (<-chan outcome, <-chan struct{}) {
	out, started := make(chan outcome, 1), make(chan struct{})
	begin := sync.OnceFunc(func() { close(started) })
	go func() {
		sum, err := b.hub.Copy(ctx, "vps-loja", engine.Task{Type: store.TypePostgres, Spec: store.JobSpec{Container: "banco"}},
			engine.Hooks{Progress: func(int64) { begin() }, Log: func(string, string) {}, Alert: func(string) {}},
			func(_ context.Context, r io.Reader) error {
				if b.fail != nil {
					return b.fail
				}
				data, err := io.ReadAll(r)
				if err != nil {
					return err
				}
				b.mu.Lock()
				defer b.mu.Unlock()
				b.got = string(data)
				return nil
			})
		out <- outcome{sum, err}
	}()
	return out, started
}

func (b *bed) release(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(b.dir, "solta"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAgenteListaECopia(t *testing.T) {
	b := setup(t)
	b.agent(t, "vps-loja", b.token)
	until(t, "conectar", func() bool { return b.hub.Online("vps-loja") })
	cs, err := b.hub.Machine("vps-loja").ListContainers(context.Background())
	if err != nil || len(cs) != 1 || cs[0].Name != "banco" || cs[0].Kind != store.TypePostgres {
		t.Fatalf("containers: %+v %v", cs, err)
	}
	b.release(t)
	out, _ := b.copy(context.Background())
	r := <-out
	if r.err != nil || r.sum.Size == 0 || r.sum.Size != int64(len(b.got)) {
		t.Fatalf("backup: %+v %v", r.sum, r.err)
	}
	if len(b.hub.uploads) != 0 {
		t.Errorf("passes abertos: %d", len(b.hub.uploads))
	}
	b.fail = errors.New("conta sem espaço")
	out, _ = b.copy(context.Background())
	if r := <-out; r.err == nil || !strings.Contains(r.err.Error(), "conta sem espaço") {
		t.Errorf("o motivo se perdeu: %v", r.err)
	}
	b.fail, b.got = nil, ""
	t.Setenv("DUMP_FAIL", "1")
	out, _ = b.copy(context.Background())
	if r := <-out; r.err == nil || !strings.Contains(r.err.Error(), "conexão perdida") || b.got != "" {
		t.Errorf("dump quebrado: %v; guardado %d bytes", r.err, len(b.got))
	}
}

func TestConexaoCaiNoMeio(t *testing.T) {
	b := setup(t)
	b.agent(t, "vps-loja", b.token)
	out, started := b.copy(context.Background())
	<-started
	first := b.hub.conn("vps-loja")
	first.ws.CloseNow()
	until(t, "cair", func() bool { return b.hub.conn("vps-loja") != first })
	b.release(t) // termina sem conexão: o resultado precisa chegar depois
	if r := <-out; r.err != nil || r.sum.Size == 0 {
		t.Fatalf("backup: %+v %v", r.sum, r.err)
	}
}

func TestCancelarNoServidor(t *testing.T) {
	b := setup(t)
	b.agent(t, "vps-loja", b.token)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out, started := b.copy(ctx)
	<-started
	cancel()
	select {
	case r := <-out:
		if r.err == nil {
			t.Error("cancelado, mas deu certo")
		}
	case <-time.After(8 * time.Second):
		t.Fatal("não cancelou")
	}
}

func TestAgenteReiniciaNoMeio(t *testing.T) {
	b := setup(t)
	stop := b.agent(t, "vps-loja", b.token)
	out, started := b.copy(context.Background())
	<-started
	stop()
	b.agent(t, "vps-loja", b.token)
	select {
	case r := <-out:
		if r.err == nil {
			t.Error("um backup interrompido deu certo")
		}
	case <-time.After(8 * time.Second):
		t.Fatal("ficou esperando para sempre")
	}
}

func TestServidorForaDoArEAcesso(t *testing.T) {
	b := setup(t)
	out, _ := b.copy(context.Background())
	if r := <-out; !errors.Is(r.err, ErrOffline) {
		t.Errorf("fora do ar: %v", r.err)
	}
	for _, h := range []string{"", "Bearer ", "Bearer errado"} {
		req, _ := http.NewRequest("GET", b.srv.URL, nil)
		req.Header.Set("Authorization", h)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%q: %d", h, resp.StatusCode)
		}
	}
	b.agent(t, "vps-loja", b.token)
	until(t, "conectar", func() bool { return b.hub.Online("vps-loja") })
	if err := b.st.RevokeServer(context.Background(), "vps-loja"); err != nil {
		t.Fatal(err)
	}
	b.hub.Kick("vps-loja")
	time.Sleep(2500 * time.Millisecond) // o agente tenta de novo após 2 s
	if b.hub.Online("vps-loja") {
		t.Error("voltou depois de revogado")
	}
}

// Um servidor não mexe no backup de outro, mesmo que descubra o código da tarefa.
func TestServidorSoAlcancaAsPropriasTarefas(t *testing.T) {
	h := NewHub(nil, nil)
	tk := &task{server: "a", done: make(chan msg, 1), hooks: engine.Hooks{Log: func(string, string) { t.Error("log aceito") }}}
	h.tasks["1"] = tk
	h.receive(&conn{server: "b", calls: map[string]chan msg{}}, msg{T: "log", ID: "1"})
	select {
	case <-tk.done:
		t.Error("resultado aceito")
	default:
	}
}

func TestCheckPanelURL(t *testing.T) {
	for in, ok := range map[string]bool{"https://b.exemplo.com/": true, "http://127.0.0.1:8081": true, "http://localhost": true,
		"http://10.0.0.2:8080": false, "http://b.exemplo.com": false, "ftp://x": false, "": false, "https://u:p@x": false} {
		if _, err := CheckPanelURL(in, false); (err == nil) != ok {
			t.Errorf("%q: %v", in, err)
		}
	}
}
