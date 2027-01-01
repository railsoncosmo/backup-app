package runner

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/railsoncosmo/hub-backup/internal/engine"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

type fakeServers struct {
	server string
	task   engine.Task
	size   int64 // o que o servidor diz ter enviado
}

func (f *fakeServers) Copy(ctx context.Context, server string, task engine.Task, _ engine.Hooks, out engine.Sink) (*engine.Summary, error) {
	f.server, f.task = server, task
	return &engine.Summary{Size: f.size, Read: 10}, out(ctx, io.LimitReader(strings.NewReader("12345"), 5))
}

func serverJob() store.Job {
	return store.Job{Name: "Banco da Loja", Type: store.TypePostgres, CronExpr: "0 2 * * *", KeepDays: 7, DestinationID: 1,
		Server: "vps-loja", Spec: store.JobSpec{Container: "db"}}
}

func TestBackupDeOutroServidor(t *testing.T) {
	e := setup(t)
	f := &fakeServers{size: 5}
	e.r.Servers = f
	run, _ := e.run(t, serverJob())
	if run.Status != store.StatusSuccess || !strings.HasPrefix(run.File, "backups/vps-loja/banco-da-loja/") || run.Server != "vps-loja" || f.server != "vps-loja" {
		t.Fatalf("execução: %+v", run)
	}
}

func TestServidorEnviouOutraCoisa(t *testing.T) {
	e := setup(t)
	e.r.Servers = &fakeServers{size: 6}
	run, _ := e.run(t, serverJob())
	if run.Status != store.StatusFailed || run.File != "" || len(e.Files("backups/vps-loja/banco-da-loja")) != 0 {
		t.Errorf("%+v %v", run, e.Files("backups/vps-loja/banco-da-loja"))
	}
}
