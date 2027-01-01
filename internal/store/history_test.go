package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestHistory(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	j := Job{Name: "j", Type: TypePostgres, CronExpr: "0 2 * * *", KeepDays: 7}
	if err := st.SaveJob(ctx, &j); err != nil {
		t.Fatal(err)
	}
	old := time.Now().AddDate(0, 0, -100).Unix()
	for _, r := range []struct {
		job    any
		name   string
		status string
		at     int64
	}{
		{j.ID, "j", StatusSuccess, old},
		{j.ID, "j", StatusFailed, time.Now().Unix()},
		{nil, "job excluído", StatusSuccess, time.Now().Unix()},
		{nil, "Manutenção: x", StatusSuccess, time.Now().Unix()},
	} {
		res, err := st.db.Exec(`INSERT INTO runs (job_id, job_name, trigger, status, started_at) VALUES (?,?,'manual',?,?)`, r.job, r.name, r.status, r.at)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		st.AddLog(ctx, id, "info", "x")
	}
	for name, c := range map[string]struct {
		f    RunFilter
		want int
	}{
		"tudo":    {RunFilter{}, 4},
		"job":     {RunFilter{JobID: j.ID}, 2},
		"falhas":  {RunFilter{Status: StatusFailed}, 1},
		"período": {RunFilter{Since: time.Now().AddDate(0, 0, -7)}, 3},
	} {
		runs, err := st.FindRuns(ctx, c.f, 50, 0)
		counts, err2 := st.CountRuns(ctx, c.f)
		n := 0
		for _, v := range counts {
			n += v
		}
		if err != nil || err2 != nil || len(runs) != c.want || n != c.want {
			t.Errorf("%s: %d linhas, %d contadas, quero %d (%v %v)", name, len(runs), n, c.want, err, err2)
		}
	}
	if p, _ := st.FindRuns(ctx, RunFilter{}, 3, 3); len(p) != 1 || p[0].StartedAt.Unix() != old {
		t.Errorf("segunda página: %+v", p)
	}
	// A limpeza tira só o log antigo; a execução continua no histórico.
	if err := st.PruneLogs(ctx, 90*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	runs, _ := st.FindRuns(ctx, RunFilter{}, 50, 0)
	logs := 0
	for _, r := range runs {
		l, _ := st.ListLogs(ctx, r.ID)
		logs += len(l)
	}
	if len(runs) != 4 || logs != 3 {
		t.Errorf("depois da limpeza: %d execuções, %d logs", len(runs), logs)
	}
}
