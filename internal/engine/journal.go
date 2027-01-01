package engine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/source"
)

// Journal anota em disco cada container parado para uma cópia. Se o programa ou a
// máquina cair antes de religá-lo, Recover faz isso na volta. Um *Journal nil não anota.
type Journal struct {
	Dir    string
	Settle time.Duration // espera entre as conferências de Recover; zero = 75 s

	mu   sync.Mutex
	busy map[string]bool // parados por uma cópia em andamento, que vai religá-los
}

const (
	parked      = ".parado"
	parkedLimit = 7 * 24 * time.Hour // depois disso, religar surpreenderia mais do que ajudaria
	recoverRuns = 4
)

func (j *Journal) path(name string) string { return filepath.Join(j.Dir, name+parked) }

// mark precisa vir antes de parar o container.
func (j *Journal) mark(name string) error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := os.MkdirAll(j.Dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(j.path(name), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(time.Now().Format(time.RFC3339) + "\n")
	if err := errors.Join(werr, f.Sync(), f.Close()); err != nil {
		return err
	}
	if d, err := os.Open(j.Dir); err == nil { // o nome do arquivo também precisa sobreviver a uma queda de energia
		_ = d.Sync()
		d.Close()
	}
	if j.busy == nil {
		j.busy = map[string]bool{}
	}
	j.busy[name] = true
	return nil
}

// release encerra a cópia. Se o container não voltou, a anotação fica para a próxima vez.
func (j *Journal) release(name string, running bool) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	delete(j.busy, name)
	if running {
		_ = os.Remove(j.path(name))
	}
}

// pending lista os containers que ninguém está cuidando de religar.
func (j *Journal) pending() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	list, _ := os.ReadDir(j.Dir)
	var out []string
	for _, f := range list {
		name, ok := strings.CutSuffix(f.Name(), parked)
		if !ok || !source.ValidName(name) || j.busy[name] {
			continue
		}
		if st, err := f.Info(); err != nil || time.Since(st.ModTime()) > parkedLimit {
			_ = os.Remove(j.path(name))
			continue
		}
		out = append(out, name)
	}
	return out
}

// Recover religa o que uma queda deixou parado. A primeira tentativa é feita antes de
// voltar; as conferências seguem em segundo plano, porque uma parada pedida logo antes
// da queda ainda pode terminar depois. alert recebe os que não voltaram.
func (j *Journal) Recover(ctx context.Context, d source.Docker, logf func(format string, a ...any), alert func(container string)) {
	if j == nil || len(j.pending()) == 0 {
		return
	}
	start := func(name string) {
		sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if err := d.Start(sctx, name); err != nil {
			logf("religando o container %s, parado por um backup interrompido: %v", name, err)
		} else {
			logf("container %s religado: um backup interrompido o tinha deixado parado", name)
		}
	}
	for _, name := range j.pending() {
		start(name)
	}
	wait := j.Settle
	if wait == 0 {
		wait = 75 * time.Second // mais que os 60 s que o docker stop espera
	}
	go func() {
		for i := 1; ; i++ {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			left := j.pending()
			for _, name := range left {
				running, err := d.IsRunning(ctx, name)
				switch {
				case ctx.Err() != nil:
					return
				case running || gone(err):
					j.release(name, true)
				case i == recoverRuns:
					alert(name)
				default:
					start(name)
				}
			}
			if len(left) == 0 || i == recoverRuns {
				return
			}
		}
	}()
}

// gone: o container foi removido, então não há o que religar.
func gone(err error) bool {
	var e *exec.ExitError
	return errors.As(err, &e) && strings.Contains(strings.ToLower(string(e.Stderr)), "no such")
}
