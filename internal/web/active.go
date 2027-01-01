package web

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/runner"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

// activeRun é uma execução em andamento, ou na fila, com os números ao vivo.
type activeRun struct {
	store.Run
	Type      string // tipo do job
	Detail    string // de onde vêm e para onde vão os dados
	Step      string // etapa atual, por extenso
	Live      runner.Live
	Total     int64
	Estimated bool // Total veio do último backup: o tamanho só é conhecido no fim
	copying   bool
}

// activeRun monta o andamento. lastTotal é o tamanho do último backup bom do job (0 = nenhum).
func (s *Server) activeRun(run store.Run, job store.Job, logs []store.LogLine, lastTotal int64) activeRun {
	a := activeRun{Run: run}
	a.Live, _ = s.Runner.Live(run.ID)
	if job.ID != 0 {
		a.Type = job.Type
		a.Total, a.Estimated = lastTotal, lastTotal > 0
	}
	for i, st := range runSteps(run, logs) {
		if st.State == "current" {
			a.Step, a.copying = st.Label, i == 1 && run.JobID.Valid
		}
	}
	return a
}

func (s *Server) activeRuns(ctx context.Context, runs []store.Run, jobs []store.Job, dests map[int64]destRow, lastOK map[int64]*store.Run) []activeRun {
	var out []activeRun
	for _, r := range runs {
		if !r.Active() {
			continue
		}
		var job store.Job
		if i := slices.IndexFunc(jobs, func(j store.Job) bool { return r.JobID.Valid && j.ID == r.JobID.Int64 }); i >= 0 {
			job = jobs[i]
		}
		var lastTotal int64
		if ok := lastOK[job.ID]; job.ID != 0 && ok != nil {
			lastTotal = ok.BytesTotal
		}
		logs, _ := s.Store.ListLogs(ctx, r.ID)
		a := s.activeRun(r, job, logs, lastTotal)
		if job.ID != 0 {
			a.Detail = jobRow{Job: job}.Source()
			if d := dests[job.DestinationID].Name; d != "" {
				a.Detail += ", para " + d
			}
		}
		out = append(out, a)
	}
	slices.Reverse(out) // a que está rodando antes das que esperam
	return out
}

// Percent vai de 1 a 99 enquanto copia; 0 = não dá para saber.
func (a activeRun) Percent() int {
	if !a.copying || a.Total <= 0 || a.Live.Done <= 0 {
		return 0
	}
	return int(max(1, min(99, a.Live.Done*100/a.Total)))
}

func (a activeRun) Amount() string {
	switch {
	case !a.copying:
		return ""
	case a.Live.Done == 0:
		return "Preparando…"
	case a.Total == 0:
		return runner.HumanBytes(a.Live.Done) + " copiados"
	case a.Estimated:
		return runner.HumanBytes(a.Live.Done) + " de cerca de " + runner.HumanBytes(a.Total)
	}
	return runner.HumanBytes(a.Live.Done) + " de " + runner.HumanBytes(a.Total)
}

func (a activeRun) Speed() string {
	if !a.copying || a.Live.Rate < 1 || a.Live.Cancelling {
		return ""
	}
	out := runner.HumanBytes(int64(a.Live.Rate)) + "/s"
	if left := float64(a.Total-a.Live.Done) / a.Live.Rate; a.Total > a.Live.Done {
		out += ", faltam " + shortLeft(time.Duration(left*float64(time.Second)))
	}
	return out
}

// shortLeft arredonda para cima: "20 s", "8 min", "1 h 6 min".
func shortLeft(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%d s", int(d.Seconds())+1)
	}
	m := int((d + time.Minute - 1) / time.Minute)
	if m < 60 {
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d h %d min", m/60, m%60)
}

func (s *Server) runCancel(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if s.Runner.Cancel(id) {
		setFlash(w, "Cancelando a execução. Pode levar alguns segundos.")
	} else {
		setFlash(w, "! Essa execução já tinha terminado.")
	}
	http.Redirect(w, r, fmt.Sprintf("/runs/%d", id), http.StatusSeeOther)
}
