// Package scheduler substitui a crontab do Linux: as expressões cron ficam no
// banco, são editadas pelo painel e recarregadas na hora, sem tocar em
// arquivos do sistema.
package scheduler

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/railsoncosmo/hub-backup/internal/runner"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

type Scheduler struct {
	c       *cron.Cron
	loc     *time.Location
	store   *store.Store
	runner  *runner.Runner
	mu      sync.Mutex
	entries map[int64]cron.EntryID // jobID -> entrada
}

func New(loc *time.Location, st *store.Store, r *runner.Runner) *Scheduler {
	return &Scheduler{
		c:       cron.New(cron.WithLocation(loc)), // 5 campos, igual à crontab
		loc:     loc,
		store:   st,
		runner:  r,
		entries: map[int64]cron.EntryID{},
	}
}

func (s *Scheduler) Start(ctx context.Context) error {
	if err := s.Reload(ctx); err != nil {
		return err
	}
	prune := func() { // os logs de execuções antigas; as execuções ficam no histórico
		if err := s.store.PruneLogs(context.Background(), 90*24*time.Hour); err != nil {
			log.Printf("limpando logs antigos: %v", err)
		}
	}
	prune()
	if _, err := s.c.AddFunc("@daily", prune); err != nil {
		return err
	}
	s.checkMissed(ctx, time.Now())
	// O intervalo curto também acorda o agendador: depois de uma suspensão, o que venceu
	// roda em até 5 minutos. A espera dá tempo de essa execução ser criada.
	if _, err := s.c.AddFunc("@every 5m", func() {
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
			s.checkMissed(ctx, time.Now())
		}
	}); err != nil {
		return err
	}
	s.c.Start()
	return nil
}

// Stop para de disparar novos jobs (os em andamento continuam no runner).
func (s *Scheduler) Stop() { <-s.c.Stop().Done() }

// Missed devolve o horário mais recente, depois de since, em que a expressão
// deveria ter rodado e não rodou (zero se nenhum). Um agendamento só conta como
// perdido alguns minutos depois da hora, para dar tempo de a execução ser criada.
func (s *Scheduler) Missed(expr string, since, now time.Time) time.Time {
	sched, err := cron.ParseStandard(expr)
	if err != nil {
		return time.Time{}
	}
	limit := now.Add(-2 * time.Minute)
	// Com o app parado há semanas, um cron frequente teria milhares de horários:
	// olha primeiro só o período mais recente.
	for _, back := range []time.Duration{time.Hour, 48 * time.Hour} {
		if from := limit.Add(-back); from.After(since) {
			if t := lastBetween(sched, from.In(s.loc), limit); !t.IsZero() {
				return t
			}
		}
	}
	return lastBetween(sched, since.In(s.loc), limit)
}

func lastBetween(sched cron.Schedule, from, limit time.Time) (last time.Time) {
	for t := sched.Next(from); !t.IsZero() && !t.After(limit); t = sched.Next(t) {
		last = t
	}
	return last
}

// checkMissed avisa, uma vez, dos backups que deviam ter rodado há mais de 10 minutos.
func (s *Scheduler) checkMissed(ctx context.Context, now time.Time) {
	jobs, err := s.store.ListJobs(ctx)
	if err != nil {
		log.Printf("conferindo horários perdidos: %v", err)
		return
	}
	last, err := s.store.LastRuns(ctx)
	if err != nil {
		log.Printf("conferindo horários perdidos: %v", err)
		return
	}
	for _, j := range jobs {
		if !j.Enabled || s.runner.IsActive(j.ID) {
			continue
		}
		since := j.UpdatedAt
		for _, t := range []time.Time{j.MissedAt, last[j.ID].StartedAt, last[j.ID].FinishedAt.Time} {
			if t.After(since) {
				since = t
			}
		}
		at := s.Missed(j.CronExpr, since, now.Add(-8*time.Minute))
		if at.IsZero() {
			continue
		}
		if err := s.store.SetJobMissed(ctx, j.ID, at); err != nil { // sem anotar, avisaria a cada 5 minutos
			log.Printf("conferindo horários perdidos: %v", err)
			continue
		}
		s.runner.Missed(j, at)
	}
}

// Reload relê todos os jobs do banco. Chamado ao salvar/ativar/excluir um job.
func (s *Scheduler) Reload(ctx context.Context) error {
	jobs, err := s.store.ListJobs(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.entries {
		s.c.Remove(id)
	}
	s.entries = map[int64]cron.EntryID{}

	for _, j := range jobs {
		if !j.Enabled {
			continue
		}
		jobID := j.ID
		id, err := s.c.AddFunc(j.CronExpr, func() {
			if _, err := s.runner.Trigger(jobID, store.TriggerScheduled); err != nil {
				log.Printf("agendador: job %d: %v", jobID, err)
			}
		})
		if err != nil {
			log.Printf("agendador: job %d (%s) com cron inválido %q: %v", j.ID, j.Name, j.CronExpr, err)
			continue
		}
		s.entries[jobID] = id
	}
	return nil
}

// Next devolve a próxima execução agendada de um job (zero se não agendado).
func (s *Scheduler) Next(jobID int64) time.Time {
	s.mu.Lock()
	id, ok := s.entries[jobID]
	s.mu.Unlock()
	if !ok {
		return time.Time{}
	}
	return s.c.Entry(id).Next
}

// Validate checa uma expressão cron (5 campos ou @daily, @hourly…).
func Validate(expr string) error {
	_, err := cron.ParseStandard(expr)
	return err
}

// Preview devolve as próximas n execuções de uma expressão, no fuso configurado.
func (s *Scheduler) Preview(expr string, n int) ([]time.Time, error) {
	sched, err := cron.ParseStandard(expr)
	if err != nil {
		return nil, err
	}
	out := make([]time.Time, 0, n)
	t := time.Now().In(s.loc)
	for range n {
		t = sched.Next(t)
		if t.IsZero() {
			break
		}
		out = append(out, t)
	}
	return out, nil
}
