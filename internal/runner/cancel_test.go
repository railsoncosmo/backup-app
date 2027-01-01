package runner

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/store"
)

func wait(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 200 {
		if ok() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("não aconteceu: " + what)
}

func TestCancelar(t *testing.T) {
	e := setup(t)
	t.Setenv("ESPERA", filepath.Join(t.TempDir(), "nunca")) // o dump fica aberto
	ctx := context.Background()
	a, b := dbJob(), dbJob()
	b.Name = "pg2"
	for _, j := range []*store.Job{&a, &b} {
		if err := e.st.SaveJob(ctx, j); err != nil {
			t.Fatal(err)
		}
	}
	run1, _ := e.r.Trigger(a.ID, store.TriggerManual)
	wait(t, "progresso", func() bool { l, _ := e.r.Live(run1); return l.Done > 0 })
	run2, _ := e.r.Trigger(b.ID, store.TriggerManual) // fica na fila

	if !e.r.Cancel(run2) {
		t.Fatal("não cancelou a que estava na fila")
	}
	wait(t, "fila cancelada", func() bool { return !e.r.IsActive(b.ID) })
	if !e.r.IsActive(a.ID) {
		t.Fatal("cancelar a da fila parou a outra")
	}
	start := time.Now()
	e.r.Cancel(run1)
	e.r.Wait()
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("cancelar levou %s", d)
	}
	for _, id := range []int64{run1, run2} {
		if r, _ := e.st.GetRun(ctx, id); !WasCancelled(r) || r.File != "" {
			t.Errorf("execução %d: %q %q %q", id, r.Status, r.Error, r.File)
		}
	}
	for _, f := range []string{a.Folder, b.Folder} {
		if got := e.Files("backups/vps-01/" + f); len(got) != 0 {
			t.Errorf("sobrou na conta: %v", got)
		}
	}
	if e.r.Cancel(run1) {
		t.Error("cancelou uma execução terminada")
	}
}

func TestVelocidade(t *testing.T) {
	var tr tracker
	t0 := time.Now()
	for i := range 10 {
		tr.update(int64(i)*200, t0.Add(time.Duration(i)*2*time.Second))
	}
	if tr.live.Rate != 100 || len(tr.samples) != 6 {
		t.Errorf("%+v", tr)
	}
}
