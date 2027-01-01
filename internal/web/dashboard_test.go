package web

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/store"
)

func TestJobNote(t *testing.T) {
	now := time.Now()
	ok := &store.Run{Status: store.StatusSuccess}
	base := jobRow{Job: store.Job{ID: 1, Name: "A", Enabled: true}, DestName: "Drive", DestReady: true, Last: ok, LastOK: ok}
	with := func(f func(*jobRow)) jobRow { j := base; f(&j); return j }
	failed := &store.Run{Status: store.StatusFailed}
	for name, c := range map[string]struct {
		row                jobRow
		tone, status, note string
	}{
		"em dia":       {base, "ok", "Executado", ""},
		"não rodou":    {with(func(j *jobRow) { j.Missed = now }), "warn", "Não executado", ""},
		"falhou":       {with(func(j *jobRow) { j.Last, j.Problem, j.Missed = failed, &problem{Title: "Motivo"}, now }), "bad", "Falha", "Motivo"},
		"interrompido": {with(func(j *jobRow) { j.Last = &store.Run{Status: store.StatusInterrupted} }), "bad", "Falha", "Parou antes"},
		"cancelado": {with(func(j *jobRow) {
			j.Last = &store.Run{Status: store.StatusInterrupted, Error: "cancelado por você antes de terminar"}
		}), "warn", "Cancelado", ""},
		"rodando":     {with(func(j *jobRow) { j.Running, j.Last = true, &store.Run{Status: store.StatusRunning} }), "busy", "Executando", ""},
		"sem conexão": {with(func(j *jobRow) { j.DestName = "" }), "bad", "Erro", "O job está sem conexão"},
		"sem preparo": {with(func(j *jobRow) { j.DestReady = false }), "warn", "Pendente", "A conexão Drive"},
		"pausado":     {with(func(j *jobRow) { j.Job.Enabled = false }), "off", "Pausado", ""},
	} {
		title := ""
		if n := c.row.Note(); n != nil {
			title = n.Title
		}
		if c.row.Tone() != c.tone || c.row.Status() != c.status || !strings.HasPrefix(title, c.note) || (c.note == "") != (title == "") {
			t.Errorf("%s: %s %s %q", name, c.row.Tone(), c.row.Status(), title)
		}
	}
}

func TestDashboardFilter(t *testing.T) {
	ok := &store.Run{Status: store.StatusSuccess}
	rows := []jobRow{
		{Job: store.Job{ID: 1, Type: store.TypePostgres, Enabled: true}, DestName: "D", DestReady: true, Last: ok},
		{Job: store.Job{ID: 2, Type: store.TypeMongo, Enabled: true}, DestName: "D", DestReady: true, Last: &store.Run{Status: store.StatusFailed}},
		{Job: store.Job{ID: 3, Type: store.TypeVolume, Enabled: true}, DestName: "D", DestReady: true, Last: ok},
	}
	for filter, want := range map[string]int{"": 3, "banco": 2, "volume": 1, "problema": 1, "inventado": 3} {
		d := dashboardData{Jobs: rows}
		d.applyFilter(filter)
		if len(d.Jobs) != want || len(d.Filters) != 4 || d.Filters[1].Count != 2 {
			t.Errorf("%q: %d jobs, %+v", filter, len(d.Jobs), d.Filters)
		}
	}
}

func TestAgenda(t *testing.T) {
	now := time.Date(2026, 12, 24, 19, 0, 0, 0, time.UTC)
	at := func(h int) upcoming { return upcoming{At: now.Add(time.Duration(h) * time.Hour)} }
	next, days := agenda([]upcoming{at(47), at(23), at(4), at(24), at(71)}, now, time.UTC)
	var got []string
	for _, d := range days {
		got = append(got, fmt.Sprintf("%s=%d", d.Label, len(d.Items)))
	}
	if want := "Amanhã, 25/12=2 sáb 26/12=1 dom 27/12=1"; !next.At.Equal(at(4).At) || strings.Join(got, " ") != want {
		t.Errorf("próximo %v, dias %q", next.At, got)
	}
	if next, days := agenda(nil, now, time.UTC); next != nil || days != nil {
		t.Error("sem agendamentos deveria vir vazio")
	}
}

// Na aba Backups, a situação só aparece quando pede atenção.
func TestAlert(t *testing.T) {
	base := jobRow{Job: store.Job{Enabled: true}, DestName: "D", DestReady: true, Last: &store.Run{Status: store.StatusSuccess}}
	failed, missed, paused, fresh := base, base, base, base
	failed.Last = &store.Run{Status: store.StatusFailed}
	missed.Missed = time.Now()
	paused.Job.Enabled = false
	fresh.Last = nil
	for want, rows := range map[string][]jobRow{"": {base, paused, fresh}, "Falha": {failed}, "Não executado": {missed}} {
		for _, r := range rows {
			if got := r.Alert(); got != want {
				t.Errorf("%q, quero %q: %+v", got, want, r)
			}
		}
	}
}
