package scheduler

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/runner"
	"github.com/railsoncosmo/hub-backup/internal/source"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

type inbox chan string

func (c inbox) Finished(context.Context, int64) error        { return nil }
func (c inbox) Alert(_ context.Context, job, _ string) error { c <- job; return nil }

func TestAvisaUmaVezDoHorarioPerdido(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "b.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r := runner.New(ctx, st, nil, source.Docker{}, nil, "vps-01", time.UTC, time.Minute, "")
	got := make(inbox, 10)
	r.Notifier = got
	s := New(time.UTC, st, r)
	for _, j := range []store.Job{{Name: "ligado", Enabled: true}, {Name: "pausado"}} {
		j.Type, j.CronExpr, j.KeepDays = store.TypeVolume, "0 * * * *", 7
		if err := st.SaveJob(ctx, &j); err != nil {
			t.Fatal(err)
		}
	}
	count := func(now time.Time) int {
		s.checkMissed(ctx, now)
		time.Sleep(100 * time.Millisecond)
		n := len(got)
		for range n {
			if name := <-got; name != "ligado" {
				t.Errorf("avisou de %s", name)
			}
		}
		return n
	}
	hour := time.Now().UTC().Truncate(time.Hour).Add(time.Hour)
	for _, c := range []struct {
		name string
		now  time.Time
		want int
	}{
		{"ainda na tolerância", hour.Add(5 * time.Minute), 0},
		{"perdeu", hour.Add(15 * time.Minute), 1},
		{"já avisado", hour.Add(20 * time.Minute), 0},
		{"perdeu vários: um aviso só", hour.Add(5*time.Hour + 15*time.Minute), 1},
	} {
		if n := count(c.now); n != c.want {
			t.Errorf("%s: %d avisos, quero %d", c.name, n, c.want)
		}
	}
}
