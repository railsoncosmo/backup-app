package runner

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/store"
)

type notices struct{ ch chan string }

func (n notices) Finished(_ context.Context, id int64) error { n.ch <- "fim"; return nil }
func (n notices) Alert(_ context.Context, job, msg string) error {
	n.ch <- job + ": " + msg
	return nil
}

func (n notices) next(t *testing.T) string {
	t.Helper()
	select {
	case s := <-n.ch:
		return s
	case <-time.After(5 * time.Second):
		t.Fatal("nenhum aviso")
		return ""
	}
}

// Um backup com arquivos a menos avisa e não apaga os completos.
func TestBackupIncompleto(t *testing.T) {
	e := setup(t)
	t.Setenv("TAR", "parcial")
	now := time.Now().UTC()
	job := volumeJob()
	job.Spec.StopContainers = nil
	dir := "backups/vps-01/" + store.Slug(job.Name)
	recente := now.AddDate(0, 0, -job.KeepDays-5).Format(stampMinute) + ".tar.gz"
	antigo := now.AddDate(0, 0, -job.KeepDays-holdDays-5).Format(stampMinute) + ".tar.gz"
	e.Put(t, dir+"/"+recente, "x")
	e.Put(t, dir+"/"+antigo, "x")
	run, _ := e.run(t, job)
	if run.Status != store.StatusSuccess || !strings.Contains(run.Warning(), "não puderam ser lidos") || !run.Stored() {
		t.Errorf("%+v", run)
	}
	got := strings.Join(e.Files(dir), " ")
	if !strings.Contains(got, recente) || strings.Contains(got, antigo) {
		t.Errorf("na conta: %s", got)
	}
}

func TestAvisosAoVoltar(t *testing.T) {
	e := setup(t)
	n := notices{make(chan string, 10)}
	posts := make(chan string, 10)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b := make([]byte, 2000)
		k, _ := r.Body.Read(b)
		posts <- string(b[:k])
	}))
	defer srv.Close()
	e.r.Notifier, e.r.WebhookURL = n, srv.URL
	ctx := context.Background()
	if _, err := e.st.CreateRun(ctx, 0, "Loja", store.TriggerScheduled); err != nil {
		t.Fatal(err)
	}
	runs, err := e.st.MarkInterrupted(ctx)
	if err != nil || len(runs) != 1 || runs[0].Status != store.StatusInterrupted {
		t.Fatalf("%+v %v", runs, err)
	}
	if again, _ := e.st.MarkInterrupted(ctx); len(again) != 0 {
		t.Error("avisaria de novo")
	}
	e.r.Interrupted(runs)
	if got := n.next(t); got != "fim" {
		t.Error(got)
	}
	if got := <-posts; !strings.Contains(got, "Loja (execução #1)") {
		t.Error(got)
	}
	e.r.Missed(store.Job{Name: "Loja"}, time.Date(2026, 12, 28, 13, 50, 0, 0, time.UTC))
	if got := n.next(t); !strings.Contains(got, "28/12/2026 às 13:50 não rodou") {
		t.Error(got)
	}
	if got := <-posts; strings.Contains(got, "#0") {
		t.Error(got)
	}
}

func TestSinalDeVida(t *testing.T) {
	e := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	e.r.base = ctx
	hits := make(chan string, 100)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { hits <- r.URL.Path }))
	defer srv.Close()
	done := make(chan struct{})
	go func() { e.r.Heartbeat(srv.URL+"/abc", 10*time.Millisecond); close(done) }()
	for range 3 {
		if got := <-hits; got != "/abc" {
			t.Error(got)
		}
	}
	e.st.Close() // sem banco, o monitor precisa perceber
	time.Sleep(50 * time.Millisecond)
	for len(hits) > 0 {
		<-hits
	}
	time.Sleep(50 * time.Millisecond)
	if len(hits) > 0 {
		t.Error("deu sinal de vida sem o banco")
	}
	cancel()
	<-done
}
