package source

import (
	"bufio"
	"context"
	"os/exec"
	"time"
)

// WatchContainers chama onChange sempre que um container é criado, ligado,
// parado ou removido, até o ctx acabar. Se o Docker cair, tenta de novo.
func (d Docker) WatchContainers(ctx context.Context, onChange func()) {
	args := []string{"events", "--filter", "type=container", "--format", "{{.Action}}"}
	for _, a := range []string{"create", "start", "die", "destroy", "pause", "unpause", "rename"} {
		args = append(args, "--filter", "event="+a)
	}
	const minWait, maxWait = 5 * time.Second, time.Minute
	wait := minWait
	for {
		began := time.Now()
		cmd := exec.CommandContext(ctx, d.Bin, args...)
		if out, err := cmd.StdoutPipe(); err == nil && cmd.Start() == nil {
			for sc := bufio.NewScanner(out); sc.Scan(); {
				onChange()
			}
			_ = cmd.Wait()
		}
		if time.Since(began) > maxWait {
			wait = minWait // ficou conectado um bom tempo: não é falha repetida
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, maxWait)
		onChange() // pode ter mudado algo enquanto não estávamos ouvindo
	}
}
