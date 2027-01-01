package runner

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/events"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

// Acompanhamento e cancelamento das execuções em andamento. Só em memória:
// não interessa depois que a execução termina.

var errCancelled = errors.New("cancelado por você antes de terminar")

// WasCancelled diz se a execução parou porque alguém clicou em Cancelar.
func WasCancelled(r store.Run) bool {
	return r.Status == store.StatusInterrupted && strings.HasPrefix(r.Error, errCancelled.Error())
}

// Live é o andamento de uma execução ativa.
type Live struct {
	Done       int64   // bytes lidos
	Rate       float64 // bytes por segundo, nos últimos segundos
	Cancelling bool
}

type sample struct {
	at   time.Time
	done int64
}

type tracker struct {
	cancel  context.CancelCauseFunc
	live    Live
	samples []sample
}

// update guarda a leitura e recalcula a velocidade nas últimas amostras.
func (t *tracker) update(done int64, now time.Time) {
	t.live.Done = done
	t.samples = append(t.samples, sample{now, done})
	if n := len(t.samples); n > 6 {
		t.samples = t.samples[n-6:]
	}
	first := t.samples[0]
	if dt := now.Sub(first.at).Seconds(); dt > 0 {
		t.live.Rate = max(0, float64(done-first.done)/dt)
	}
}

// Live devolve o andamento de uma execução; false se ela já terminou.
func (r *Runner) Live(runID int64) (Live, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t := r.tracked[runID]; t != nil {
		return t.live, true
	}
	return Live{}, false
}

// Cancel pede para uma execução parar, na fila ou em andamento. Devolve false
// se ela já terminou. A parada leva alguns segundos: o que já foi
// enviado é descartado, e containers parados para o backup são religados.
func (r *Runner) Cancel(runID int64) bool {
	r.mu.Lock()
	t := r.tracked[runID]
	if t != nil {
		t.live.Cancelling = true
	}
	r.mu.Unlock()
	if t == nil {
		return false
	}
	t.cancel(errCancelled)
	r.Events.Publish(events.Event{Type: events.TypeRun, RunID: runID, Phase: events.PhaseProgress})
	return true
}

func (r *Runner) progress(runID int64, done int64) {
	r.mu.Lock()
	if t := r.tracked[runID]; t != nil {
		t.update(done, time.Now())
	}
	r.mu.Unlock()
	r.Events.Publish(events.Event{Type: events.TypeRun, RunID: runID, Phase: events.PhaseProgress})
}
