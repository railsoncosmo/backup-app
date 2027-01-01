package runner

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/railsoncosmo/hub-backup/internal/store"
)

type fakeNotifier struct {
	st   *store.Store
	seen []string
}

func (f *fakeNotifier) Finished(ctx context.Context, id int64) error {
	run, err := f.st.GetRun(ctx, id)
	f.seen = append(f.seen, run.Status)
	if err == nil {
		err = errors.New("fora do ar")
	}
	return err
}
func (f *fakeNotifier) Alert(context.Context, string, string) error { return nil }

// O aviso sai com o resultado já gravado, e não chegar não muda o backup.
func TestNotifier(t *testing.T) {
	e := setup(t)
	n := &fakeNotifier{st: e.st}
	e.r.Notifier = n
	run, _ := e.run(t, dbJob())
	if run.Status != store.StatusSuccess {
		t.Errorf("%+v", run)
	}
	t.Setenv("DUMP_FAIL", "1")
	job := dbJob()
	job.Name = "pg2"
	e.run(t, job)
	if got := strings.Join(n.seen, " "); got != store.StatusSuccess+" "+store.StatusFailed {
		t.Errorf("avisos: %s", got)
	}
}
