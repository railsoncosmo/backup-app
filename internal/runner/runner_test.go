package runner

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/events"
	"github.com/railsoncosmo/hub-backup/internal/source"
	"github.com/railsoncosmo/hub-backup/internal/store"
	"github.com/railsoncosmo/hub-backup/internal/vault"
	"github.com/railsoncosmo/hub-backup/internal/vault/vaulttest"
)

// fakeDest: todo job vai para a mesma conta de teste.
type fakeDest struct{}

func (fakeDest) TargetFor(context.Context, int64) (vault.Target, string, error) {
	return vaulttest.Target(), "teste", nil
}

type env struct {
	st *store.Store
	r  *Runner
	*vaulttest.Account
}

func setup(t *testing.T) env {
	t.Helper()
	acc := vaulttest.New(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "backup.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.SaveDestination(context.Background(), &store.Destination{Name: "teste", Kind: store.DestS3, Settings: "{}"}); err != nil {
		t.Fatal(err)
	}
	r := New(context.Background(), st, acc.Vault, source.Docker{Bin: acc.Bin}, fakeDest{}, "vps-01", time.UTC, time.Minute, "")
	return env{st, r, acc}
}

func (e env) run(t *testing.T, job store.Job) (store.Run, string) {
	t.Helper()
	ctx := context.Background()
	if err := e.st.SaveJob(ctx, &job); err != nil {
		t.Fatal(err)
	}
	runID, err := e.r.Trigger(job.ID, store.TriggerManual)
	if err != nil {
		t.Fatal(err)
	}
	e.r.Wait()
	run, err := e.st.GetRun(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	return run, e.Calls()
}

func dbJob() store.Job {
	return store.Job{Name: "pg", Type: store.TypePostgres, CronExpr: "0 2 * * *", KeepDays: 7, DestinationID: 1,
		Spec: store.JobSpec{Container: "postgres", DBName: "app"}}
}

// Dump que falha no meio não vira arquivo, e a limpeza não roda.
func TestDumpFalhaNoMeioNaoViraBackup(t *testing.T) {
	e := setup(t)
	t.Setenv("DUMP_FAIL", "1")
	e.Put(t, "backups/vps-01/pg/2020-01-01_0200.sql.gz", "antigo")

	run, _ := e.run(t, dbJob())

	if run.Status != store.StatusFailed || !strings.Contains(run.Error, "dump falhou") || run.File != "" {
		t.Errorf("%+v", run)
	}
	if got := e.Files("backups/vps-01/pg"); len(got) != 1 {
		t.Errorf("na conta: %v", got)
	}
}

func TestBackupELimpeza(t *testing.T) {
	e := setup(t)
	dir := "backups/vps-01/pg"
	keep := []string{"2020-01-01_0200.tar.gz", "2020-01-01.sql.gz", "anotacoes.txt", "2020-99-01_0200.sql.gz"} // não são backups deste job
	for _, f := range append(keep, "2020-01-01_0200.sql.gz", "2020-01-02_020001.sql.gz", "2020-01-03_0200.sql.gz.enviando") {
		e.Put(t, dir+"/"+f, "x")
	}
	run, calls := e.run(t, dbJob())
	if run.Status != store.StatusSuccess || !strings.HasPrefix(run.File, dir+"/") || !strings.HasSuffix(run.File, ".sql.gz") || !run.Stored() || run.BytesAdded == 0 || run.BytesTotal == 0 {
		t.Fatalf("%+v", run)
	}
	got := strings.Join(e.Files(dir), " ")
	if n := len(e.Files(dir)); n != len(keep)+1 {
		t.Errorf("na conta: %s", got)
	}
	for _, f := range append(keep, filepath.Base(run.File)) {
		if !strings.Contains(got, f) {
			t.Errorf("sumiu %s", f)
		}
	}
	if strings.Contains(calls, "senha-que-nao-pode-vazar") {
		t.Error("credencial na linha de comando")
	}
}

// Sem conseguir gravar, nada do que já existia é removido.
func TestContaRecusa(t *testing.T) {
	for _, step := range []string{"lsjson", "rcat", "moveto"} {
		t.Run(step, func(t *testing.T) {
			e := setup(t)
			t.Setenv("FALHA", step)
			e.Put(t, "backups/vps-01/pg/2020-01-01_0200.sql.gz", "antigo")
			run, _ := e.run(t, dbJob())
			if run.Status != store.StatusFailed || !strings.Contains(run.Error, "AccessDenied") || run.File != "" {
				t.Errorf("%+v", run)
			}
			if got := e.Files("backups/vps-01/pg"); len(got) != 1 {
				t.Errorf("na conta: %v", got)
			}
		})
	}
}

// As telas recebem as fases em ordem e, ao saber do fim, já encontram o job livre.
func TestEventosDaExecucao(t *testing.T) {
	e := setup(t)
	e.r.Events = events.NewHub()
	ch, cancel := e.r.Events.Subscribe()
	defer cancel()
	job := dbJob()
	if err := e.st.SaveJob(context.Background(), &job); err != nil {
		t.Fatal(err)
	}
	runID, err := e.r.Trigger(job.ID, store.TriggerManual)
	if err != nil {
		t.Fatal(err)
	}
	var phases []string
	logs := 0
	for ev := range ch {
		if ev.RunID != runID {
			t.Fatalf("evento de outra execução: %+v", ev)
		}
		if ev.Type == events.TypeLog {
			logs++
			continue
		}
		phases = append(phases, ev.Phase)
		if ev.Phase == events.PhaseFinished {
			if e.r.IsActive(job.ID) {
				t.Error("job ainda ativo quando o fim foi avisado")
			}
			if ev.Status != store.StatusSuccess {
				t.Errorf("status = %q", ev.Status)
			}
			break
		}
	}
	e.r.Wait()
	if got := strings.Join(phases, ","); got != "queued,started,finished" {
		t.Errorf("fases = %s", got)
	}
	if logs == 0 {
		t.Error("nenhum evento de log")
	}
}

func volumeJob() store.Job {
	return store.Job{Name: "vol", Type: store.TypeVolume, CronExpr: "0 2 * * *", KeepDays: 7, DestinationID: 1,
		Spec: store.JobSpec{Volumes: []string{"dados"}, StopContainers: []string{"app"}}}
}

func TestContainerLigadoEParadoEReligado(t *testing.T) {
	e := setup(t)

	run, calls := e.run(t, volumeJob())

	if run.Status != store.StatusSuccess {
		t.Fatalf("status = %q (%s)", run.Status, run.Error)
	}
	if !strings.Contains(calls, "stop --time 60 app") || !strings.Contains(calls, "start app") {
		t.Errorf("container deveria ser parado e religado; chamadas:\n%s", calls)
	}
}

func TestContainerJaParadoNaoEReligado(t *testing.T) {
	e := setup(t)
	t.Setenv("RUNNING", "false")

	run, calls := e.run(t, volumeJob())

	if run.Status != store.StatusSuccess {
		t.Fatalf("status = %q (%s)", run.Status, run.Error)
	}
	if strings.Contains(calls, "stop ") || strings.Contains(calls, "start ") {
		t.Errorf("container já parado não deveria ser tocado; chamadas:\n%s", calls)
	}
}
