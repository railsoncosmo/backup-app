package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/store"
)

// Avisos do que não passa por uma execução normal: o que parou com o painel, o que nem
// chegou a rodar e o sinal de vida para um monitor externo.

const (
	noticeTries = 10
	noticeWait  = time.Minute
)

// announce insiste por alguns minutos: logo depois de ligar, a rede pode não ter voltado.
func (r *Runner) announce(what string, send func(context.Context) error) {
	if r.Notifier == nil {
		return
	}
	go func() {
		for i := 1; ; i++ {
			ctx, cancel := context.WithTimeout(r.base, 45*time.Second)
			err := send(ctx)
			cancel()
			if err == nil || r.base.Err() != nil {
				return
			}
			if i == noticeTries {
				log.Printf("%s: o aviso pelo Telegram não foi enviado: %v", what, err)
				return
			}
			select {
			case <-r.base.Done():
				return
			case <-time.After(noticeWait):
			}
		}
	}()
}

// Interrupted avisa das execuções que caíram junto com o painel.
func (r *Runner) Interrupted(runs []store.Run) {
	for _, x := range runs {
		go r.notify(x.JobName, x.ID, x.Error)
		r.announce(fmt.Sprintf("run %d", x.ID), func(ctx context.Context) error { return r.Notifier.Finished(ctx, x.ID) })
	}
}

// Missed avisa de um backup que não rodou no horário.
func (r *Runner) Missed(job store.Job, at time.Time) {
	r.Attention(job.Name, "O backup de "+at.In(r.Location).Format("02/01/2006 às 15:04")+
		" não rodou. O painel provavelmente estava desligado, ou a máquina, suspensa. Faça um backup manual ou espere o próximo horário.")
}

// Attention avisa de um problema fora de uma execução.
func (r *Runner) Attention(name, msg string) {
	log.Printf("atenção: %s: %s", name, msg)
	go r.post("⚠️ Atenção", name, 0, msg)
	r.announce(name, func(ctx context.Context) error { return r.Notifier.Alert(ctx, name, msg) })
}

// Heartbeat chama o endereço de um monitor, como o Healthchecks, a cada intervalo. Se o
// painel parar, é o monitor que avisa: daqui não sairia nada.
func (r *Runner) Heartbeat(addr string, every time.Duration) {
	beat := func() error {
		ctx, cancel := context.WithTimeout(r.base, 15*time.Second)
		defer cancel()
		if err := r.Store.Ping(ctx); err != nil { // sem banco não há backup: melhor o monitor avisar
			return fmt.Errorf("banco: %w", err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
		if err != nil {
			return errors.New("o endereço em heartbeat_url é inválido")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			var u *url.Error // o texto completo traz o endereço, que é secreto
			if errors.As(err, &u) {
				err = u.Err
			}
			return err
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		if resp.StatusCode >= 300 {
			return fmt.Errorf("o monitor respondeu %d", resp.StatusCode)
		}
		return nil
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if err := beat(); err != nil && r.base.Err() == nil {
			log.Printf("sinal de vida: %v", err)
		}
		select {
		case <-r.base.Done():
			return
		case <-t.C:
		}
	}
}
