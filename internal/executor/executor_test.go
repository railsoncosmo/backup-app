package executor

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/engine"
	"github.com/railsoncosmo/hub-backup/internal/source"
	"github.com/railsoncosmo/hub-backup/internal/store"
	"github.com/railsoncosmo/hub-backup/internal/vault/vaulttest"
)

var quiet = engine.Hooks{Progress: func(int64) {}, Log: func(string, string) {}, Alert: func(string) {}}

func start(t *testing.T, bin string, allowStop bool) (Client, func()) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ex") // o caminho de um socket tem limite de tamanho
	if err != nil {
		t.Fatal(err)
	}
	c := Client{Socket: filepath.Join(dir, "s")}
	l, err := Listen(c.Socket)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = (&Server{Engine: engine.Engine{Docker: source.Docker{Bin: bin}, Image: "r"}, AllowStop: allowStop}).Serve(ctx, l)
		close(done)
	}()
	stop := func() { cancel(); <-done }
	t.Cleanup(func() { stop(); os.RemoveAll(dir) })
	return c, stop
}

func db() engine.Task {
	return engine.Task{Type: store.TypePostgres, Spec: store.JobSpec{Container: "banco"}}
}

func read(into *string) engine.Sink {
	return func(_ context.Context, r io.Reader) error {
		gz, err := gzip.NewReader(r)
		if err != nil {
			return err
		}
		b, err := io.ReadAll(gz)
		*into = string(b)
		return err
	}
}

func TestCopia(t *testing.T) {
	a, ctx := vaulttest.New(t), context.Background()
	c, _ := start(t, a.Bin, false)
	if st, err := os.Stat(c.Socket); err != nil || st.Mode().Perm() != 0o660 {
		t.Errorf("permissão do socket: %v %v", st.Mode(), err)
	}
	if cs, err := c.ListContainers(ctx); err != nil || len(cs) != 1 || cs[0].Name != "banco" {
		t.Errorf("%v %v", cs, err)
	}
	var got string
	sum, err := c.Copy(ctx, db(), quiet, read(&got))
	if err != nil || !strings.HasSuffix(got, "FIM;\n") || sum.Read != int64(len(got)) || len(sum.SHA256) != 64 {
		t.Errorf("banco: %+v %v %q", sum, err, got)
	}
	vol := engine.Task{Type: store.TypeVolume, Spec: store.JobSpec{Volumes: []string{"v"}}}
	t.Setenv("TAR", "parcial")
	if sum, err = c.Copy(ctx, vol, quiet, read(&got)); !errors.Is(err, engine.ErrPartial) || sum == nil || sum.Size == 0 {
		t.Errorf("parcial: %+v %v", sum, err)
	}
	// Dump que quebra no meio: quem recebe não pode achar que terminou.
	t.Setenv("DUMP_FAIL", "1")
	var rerr error
	_, err = c.Copy(ctx, db(), quiet, func(_ context.Context, r io.Reader) error { _, rerr = io.Copy(io.Discard, r); return rerr })
	if err == nil || rerr == nil || !strings.Contains(err.Error(), "conexão perdida") {
		t.Errorf("dump quebrado: %v; quem recebeu viu %v", err, rerr)
	}
	t.Setenv("DUMP_FAIL", "")
	full := errors.New("sem espaço")
	if _, err = c.Copy(ctx, db(), quiet, func(context.Context, io.Reader) error { return full }); !errors.Is(err, full) {
		t.Errorf("recusa de quem recebe: %v", err)
	}
	if _, err = (Client{Socket: "/tmp/nao-existe"}).Copy(ctx, db(), quiet, read(&got)); err == nil || !strings.Contains(err.Error(), "executor") {
		t.Errorf("sem executor: %v", err)
	}
}

// O agente invadido manda o que quiser pelo socket. Nada além de ler pode chegar ao Docker.
func TestAgenteInvadido(t *testing.T) {
	a := vaulttest.New(t)
	c, _ := start(t, a.Bin, false)
	raw := func(s string) end {
		t.Helper()
		conn, err := net.Dial("unix", c.Socket)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_, _ = io.WriteString(conn, s)
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		for {
			kind, b, err := readFrame(conn)
			if err != nil {
				return end{Err: "conexão fechada"}
			}
			if kind == frameEnd {
				var e end
				_ = json.Unmarshal(b, &e)
				return e
			}
		}
	}
	for _, req := range []string{
		`{"op":"rm","name":"banco"}`, `{"op":"exec","name":"banco"}`, `{"op":"stop","name":"banco"}`, `{"op":"run"}`, `{"op":""}`,
		`{"op":"inspect","name":"--format"}`, `{"op":"inspect","name":"a; rm -rf /"}`, `{"op":"usage","name":"-a"}`,
		`{"op":"copy","task":{"Type":"volume","Spec":{"volumes":["/"]}}}`,
		`{"op":"copy","task":{"Type":"volume","Spec":{"volumes":["/var/run/docker.sock"]}}}`,
		`{"op":"copy","task":{"Type":"volume","Spec":{"volumes":["v:/x:rw"]}}}`,
		`{"op":"copy","task":{"Type":"volume","Spec":{"volumes":["../etc"]}}}`,
		`{"op":"copy","task":{"Type":"volume","Spec":{"volumes":["v"],"stop_containers":["banco"]}}}`,
		`{"op":"copy","task":{"Type":"postgres","Spec":{"container":"--privileged"}}}`,
		`{"op":"copy","task":{"Type":"postgres","Spec":{"container":"banco","db_name":"x; DROP TABLE y"}}}`,
		`{"op":"copy","task":{"Type":"postgres","Spec":{"container":"banco","db_user":"$(id)"}}}`,
		`{"op":"copy","task":{"Type":"shell","Spec":{"container":"banco"}}}`,
		`lixo`, `{"op":"` + strings.Repeat("a", maxRequest) + `"}`,
	} {
		if e := raw(req); e.Err == "" {
			t.Errorf("aceitou %.90s", req)
		}
	}
	if calls := a.Calls(); calls != "" {
		t.Errorf("chegou ao Docker:\n%s", calls)
	}
}

const slowStop = `#!/bin/sh
echo "$1" >> "$0.log"
case "$1" in inspect) echo true ;; run) exec sleep 30 ;; esac
`

// Cancelar, perder o agente ou parar o executor: o container parado sempre volta.
func TestContainerVoltaSempre(t *testing.T) {
	task := engine.Task{Type: store.TypeVolume, Spec: store.JobSpec{Volumes: []string{"v"}, StopContainers: []string{"app"}}}
	for name, interrupt := range map[string]func(cancel, stop func()){
		"cancelado":       func(cancel, _ func()) { cancel() },
		"executor parado": func(_, stop func()) { stop() },
	} {
		t.Run(name, func(t *testing.T) {
			bin := filepath.Join(t.TempDir(), "docker")
			if err := os.WriteFile(bin, []byte(slowStop), 0o755); err != nil {
				t.Fatal(err)
			}
			log := func() string { b, _ := os.ReadFile(bin + ".log"); return string(b) }
			c, stop := start(t, bin, true)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := c.Copy(ctx, task, quiet, func(_ context.Context, r io.Reader) error { _, err := io.Copy(io.Discard, r); return err })
				done <- err
			}()
			for end := time.Now().Add(8 * time.Second); !strings.Contains(log(), "run") && time.Now().Before(end); {
				time.Sleep(10 * time.Millisecond)
			}
			interrupt(cancel, stop)
			select {
			case err := <-done:
				if err == nil {
					t.Error("interrompido, mas deu certo")
				}
			case <-time.After(10 * time.Second):
				t.Fatal("não terminou")
			}
			if !strings.HasSuffix(log(), "start\n") {
				t.Errorf("não religou:\n%s", log())
			}
		})
	}
}
