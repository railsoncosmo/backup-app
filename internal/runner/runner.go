// Package runner executa os jobs: um de cada vez, registrando status,
// progresso, resultado e log no SQLite.
package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/engine"
	"github.com/railsoncosmo/hub-backup/internal/events"
	"github.com/railsoncosmo/hub-backup/internal/source"
	"github.com/railsoncosmo/hub-backup/internal/store"
	"github.com/railsoncosmo/hub-backup/internal/vault"
)

var ErrAlreadyActive = errors.New("este job já está na fila ou executando")

// Destinations resolve o destino (endereço + credenciais) de um job.
type Destinations interface {
	TargetFor(ctx context.Context, destID int64) (vault.Target, string, error)
}

// Servers faz a cópia em outro servidor (ver fleet.Hub).
type Servers interface {
	Copy(ctx context.Context, server string, task engine.Task, h engine.Hooks, out engine.Sink) (*engine.Summary, error)
}

// Notifier avisa o usuário (ver notify.Service).
type Notifier interface {
	Finished(ctx context.Context, runID int64) error
	Alert(ctx context.Context, job, msg string) error
}

type Runner struct {
	Store      *store.Store
	Vault      *vault.Vault
	Docker     source.Docker
	Dest       Destinations
	Host       string         // pasta dos backups desta máquina
	Location   *time.Location // fuso do nome dos arquivos
	MaxRun     time.Duration
	WebhookURL string
	Notifier   Notifier        // nil = ninguém para avisar
	Servers    Servers         // os outros servidores; nil = nenhum
	Events     *events.Hub     // avisa as telas abertas; nil = ninguém ouvindo
	Journal    *engine.Journal // containers parados por uma cópia; nil = não anota

	base    context.Context // cancelado no desligamento do serviço
	mu      sync.Mutex
	slots   map[string]chan struct{} // 1 execução por vez em cada servidor
	active  map[int64]bool           // jobs na fila ou executando
	tracked map[int64]*tracker       // por ID da execução ativa
	wg      sync.WaitGroup
}

func New(base context.Context, st *store.Store, v *vault.Vault, d source.Docker, dest Destinations, host string, loc *time.Location, maxRun time.Duration, webhook string) *Runner {
	return &Runner{Store: st, Vault: v, Docker: d, Dest: dest, Host: host, Location: loc, MaxRun: maxRun, WebhookURL: webhook,
		base: base, slots: map[string]chan struct{}{}, active: map[int64]bool{}, tracked: map[int64]*tracker{}}
}

func (r *Runner) slot(server string) chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.slots[server] == nil {
		r.slots[server] = make(chan struct{}, 1)
	}
	return r.slots[server]
}

// Wait espera as execuções em andamento terminarem (desligamento).
func (r *Runner) Wait() { r.wg.Wait() }

func (r *Runner) IsActive(jobID int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active[jobID]
}

// Trigger enfileira um job e retorna o ID da execução imediatamente.
func (r *Runner) Trigger(jobID int64, trigger string) (int64, error) {
	job, err := r.Store.GetJob(r.base, jobID)
	if err != nil {
		return 0, err
	}
	return r.enqueue(jobID, job.Server, job.Name, trigger, func(ctx context.Context, runID int64) store.Run {
		return r.backup(ctx, runID, job)
	})
}

func (r *Runner) enqueue(key int64, server, name, trigger string, fn func(context.Context, int64) store.Run) (int64, error) {
	r.mu.Lock()
	if r.active[key] {
		r.mu.Unlock()
		return 0, ErrAlreadyActive
	}
	r.active[key] = true
	r.mu.Unlock()

	runID, err := r.Store.CreateRun(r.base, key, name, trigger)
	if err != nil {
		r.release(key)
		return 0, err
	}

	ctx, cancel := context.WithCancelCause(r.base)
	r.mu.Lock()
	r.tracked[runID] = &tracker{cancel: cancel}
	r.mu.Unlock()

	ev := events.Event{Type: events.TypeRun, RunID: runID, Name: name, Trigger: trigger}
	r.publish(ev, events.PhaseQueued, store.StatusQueued)

	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer cancel(nil)
		res := r.execute(ctx, r.slot(server), ev, fn)
		r.mu.Lock()
		delete(r.tracked, runID)
		r.mu.Unlock()
		// Só avisa depois de liberar: quem recebe já encontra o job disponível.
		r.release(key)
		r.publish(ev, events.PhaseFinished, res.Status)
		if res.Status == store.StatusFailed {
			r.notify(name, runID, res.Error)
		}
		if !WasCancelled(res) {
			r.tell(runID, func(ctx context.Context) error { return r.Notifier.Finished(ctx, runID) })
		}
	}()
	return runID, nil
}

// execute espera a vez, roda fn e grava o resultado.
func (r *Runner) execute(ctx context.Context, slot chan struct{}, ev events.Event, fn func(context.Context, int64) store.Run) store.Run {
	runID := ev.RunID
	select {
	case slot <- struct{}{}:
	default:
		r.logf(runID, "info", "aguardando outra execução terminar…")
		select {
		case slot <- struct{}{}:
		case <-ctx.Done():
			res := store.Run{ID: runID, Status: store.StatusInterrupted, Error: "serviço desligado antes de iniciar"}
			if r.base.Err() == nil {
				res.Error = errCancelled.Error()
			}
			r.finish(res)
			return res
		}
	}
	defer func() { <-slot }()

	_ = r.Store.MarkRunning(r.base, runID)
	r.publish(ev, events.PhaseStarted, store.StatusRunning)
	tctx, cancel := context.WithTimeout(ctx, r.MaxRun)
	defer cancel()

	res := fn(tctx, runID)
	res.ID = runID
	if res.Status == "" {
		res.Status = store.StatusSuccess
	}
	if res.Status == store.StatusFailed && r.base.Err() != nil {
		res.Status = store.StatusInterrupted
	}
	if res.Status == store.StatusFailed && context.Cause(ctx) == errCancelled {
		if res.File != "" { // só faltava remover os antigos: o backup em si está completo
			res.Status, res.Error = store.StatusSuccess, ""
			r.logf(runID, "aviso", "cancelado durante a remoção dos backups antigos; o backup novo está completo")
		} else {
			res.Status, res.Error = store.StatusInterrupted, errCancelled.Error()
		}
	}
	r.finish(res)
	return res
}

func (r *Runner) publish(ev events.Event, phase, status string) {
	ev.Phase, ev.Status = phase, status
	r.Events.Publish(ev)
}

func (r *Runner) release(key int64) {
	r.mu.Lock()
	delete(r.active, key)
	r.mu.Unlock()
}

func (r *Runner) finish(res store.Run) {
	// contexto próprio: precisa gravar mesmo se o serviço estiver desligando
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if res.Error != "" {
		level := "erro"
		if WasCancelled(res) || res.Status == store.StatusSuccess {
			level = "aviso"
		}
		r.logf(res.ID, level, res.Error)
	}
	r.logf(res.ID, "info", "finalizado: "+res.Status)
	if err := r.Store.FinishRun(ctx, res); err != nil {
		log.Printf("run %d: gravando resultado: %v", res.ID, err)
	}
}

// ---------- utilidades ----------

func (r *Runner) logf(runID int64, level, msg string) {
	// recuado: um texto vindo de outro servidor não se passa por outra linha do log
	log.Printf("run %d [%s] %s", runID, level, strings.ReplaceAll(msg, "\n", "\n    "))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = r.Store.AddLog(ctx, runID, level, msg)
	r.Events.Publish(events.Event{Type: events.TypeLog, RunID: runID})
}

// tell avisa pelo Telegram. Um aviso que não chega fica no log, sem mudar o resultado do backup.
func (r *Runner) tell(runID int64, send func(context.Context) error) {
	if r.Notifier == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second) // vale mesmo com o serviço desligando
	defer cancel()
	if err := send(ctx); err != nil {
		r.logf(runID, "aviso", "o aviso pelo Telegram não foi enviado: "+err.Error())
	}
}

// notify envia um POST JSON compatível com Slack ("text") e Discord ("content").
func (r *Runner) notify(name string, runID int64, msg string) {
	r.post("❌ Backup falhou", name, runID, msg)
}

// warn avisa de algo a conferir num backup que deu certo.
func (r *Runner) warn(name string, runID int64, msg string) {
	r.post("⚠️ Confira este backup", name, runID, msg)
}

func (r *Runner) post(title, name string, runID int64, msg string) {
	if r.WebhookURL == "" {
		return
	}
	if runID > 0 {
		name = fmt.Sprintf("%s (execução #%d)", name, runID)
	}
	text := title + ": " + name + "\n" + msg
	body, _ := json.Marshal(map[string]string{"text": text, "content": text})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.WebhookURL, bytes.NewReader(body))
	if err != nil {
		log.Print("webhook: o endereço em webhook_url é inválido")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		var u *url.Error // o texto completo traz o endereço, que é secreto
		if errors.As(err, &u) {
			err = u.Err
		}
		log.Printf("webhook: %v", err)
		return
	}
	resp.Body.Close()
}

func HumanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
