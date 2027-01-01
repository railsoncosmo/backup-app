// Package engine faz a cópia em si: para containers, lê os dados, compacta e
// entrega o arquivo. É o mesmo código no painel e no agente dos outros servidores.
package engine

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/source"
	"github.com/railsoncosmo/hub-backup/internal/store"
	"github.com/railsoncosmo/hub-backup/internal/vault"
)

// Task é um backup a fazer.
type Task struct {
	Type string
	Spec store.JobSpec
}

// Hooks recebem o andamento.
type Hooks struct {
	Progress func(read int64) // bytes lidos até agora, sem compactar
	Log      func(level, msg string)
	Alert    func(msg string) // algo que a pessoa precisa saber já, como um container que não religou
}

// Summary descreve o arquivo gerado.
type Summary struct {
	Read   int64  `json:"read"` // tamanho original
	Size   int64  `json:"size"` // tamanho compactado
	SHA256 string `json:"sha256"`
}

// Sink recebe o arquivo compactado. Se r falhar, o que chegou está incompleto e
// não pode ser guardado.
type Sink func(ctx context.Context, r io.Reader) error

// ErrPartial acompanha um resumo válido: o backup vale, com alguns arquivos a menos.
var ErrPartial = errors.New("backup concluído, mas alguns arquivos não puderam ser lidos")

type Engine struct {
	Docker  source.Docker
	Image   string   // imagem com o tar que lê os volumes
	Owner   string   // identifica este app nos containers temporários
	Journal *Journal // o que está parado agora, para religar depois de uma queda
}

// Copy executa a tarefa. Fora ErrPartial, em qualquer erro o arquivo não vale.
func (e Engine) Copy(ctx context.Context, task Task, h Hooks, out Sink) (*Summary, error) {
	cctx, stop := context.WithCancel(ctx)
	defer stop()
	var cmd *exec.Cmd
	var err error
	what := "dump"
	switch task.Type {
	case store.TypeVolume:
		what = "leitura dos volumes"
		for _, v := range task.Spec.Volumes {
			if err := e.Docker.CheckVolume(ctx, v); err != nil {
				return nil, err
			}
		}
		cmd, err = e.Docker.VolumesCommand(cctx, task.Spec.Volumes, e.Image, fmt.Sprintf("%s%08x", vault.Prefix, rand.Uint32()), "hub-backup="+e.Owner)
		if err != nil {
			return nil, err
		}
		restart, err := e.stopContainers(ctx, task.Spec.StopContainers, h)
		defer restart()
		if err != nil {
			return nil, err
		}
		h.Log("info", "copiando os volumes: "+strings.Join(task.Spec.Volumes, ", "))
	case store.TypePostgres, store.TypeMySQL, store.TypeMongo:
		if cmd, err = e.Docker.DumpCommand(cctx, store.Job{Type: task.Type, Spec: task.Spec}); err != nil {
			return nil, err
		}
		h.Log("info", "dump "+task.Type+" do container "+task.Spec.Container)
	default:
		return nil, fmt.Errorf("tipo de job desconhecido: %s", task.Type)
	}

	pr, pw := io.Pipe()
	type result struct {
		sum     Summary
		partial bool
		err     error
	}
	done := make(chan result, 1)
	go func() {
		var r result
		r.sum, r.partial, r.err = produce(cmd, stop, pw, h)
		if r.err != nil {
			pw.CloseWithError(r.err) // quem recebe sabe que está incompleto
		} else {
			pw.Close()
		}
		done <- r
	}()
	serr := out(ctx, pr)
	pr.CloseWithError(errRefused)
	r := <-done
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case r.err != nil && !errors.Is(r.err, errRefused):
		return nil, fmt.Errorf("%s falhou: %w", what, r.err)
	case serr != nil:
		return nil, serr
	case r.err != nil:
		return nil, errors.New("o arquivo não foi recebido até o fim")
	case r.partial:
		return &r.sum, ErrPartial
	}
	return &r.sum, nil
}

var errRefused = errors.New("quem recebia o arquivo parou")

// produce roda o comando e escreve em w a saída compactada.
func produce(cmd *exec.Cmd, stop func(), w io.Writer, h Hooks) (sum Summary, partial bool, err error) {
	var stderr lastBytes
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return sum, false, err
	}
	if err := cmd.Start(); err != nil {
		return sum, false, err
	}
	hash := sha256.New()
	size := &counter{w: io.MultiWriter(w, hash)}
	buf := bufio.NewWriterSize(size, 256<<10)
	gz, _ := gzip.NewWriterLevel(buf, 4) // dumps ficam quase tão pequenos quanto no nível máximo, bem mais rápido
	read := &counter{w: gz}
	ended := make(chan struct{})
	go func() {
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ended:
				return
			case <-tick.C:
				h.Progress(read.n.Load())
			}
		}
	}()
	_, cerr := io.CopyBuffer(struct{ io.Writer }{read}, stdout, make([]byte, 256<<10))
	close(ended)
	if cerr != nil {
		stop()
	}
	werr := cmd.Wait()
	sum.Read = read.n.Load()
	msg := stderr.String()
	switch {
	case cerr != nil:
		return sum, false, cerr
	case werr != nil && strings.Contains(msg, "short read"):
		return sum, false, errors.New("um arquivo mudou durante a cópia (short read)")
	case werr != nil && strings.Contains(msg, "error exit delayed"): // tar: só pulou o que não conseguiu ler
		partial = true
	case werr != nil:
		return sum, false, fmt.Errorf("%w: %s", werr, msg)
	case sum.Read == 0:
		return sum, false, errors.New("nenhum dado foi lido")
	}
	if msg != "" {
		h.Log("aviso", msg)
	}
	if err = errors.Join(gz.Close(), buf.Flush()); err != nil {
		return sum, false, err
	}
	sum.Size, sum.SHA256 = size.n.Load(), hex.EncodeToString(hash.Sum(nil))
	return sum, partial, nil
}

// stopContainers para os containers pedidos e devolve como religá-los. Eles são
// religados mesmo em falha, cancelamento ou se a parada falhar no meio.
func (e Engine) stopContainers(ctx context.Context, names []string, h Hooks) (restart func(), err error) {
	var stopped []string
	restart = func() {
		for _, c := range stopped {
			sctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			err := e.Docker.Start(sctx, c)
			e.Journal.release(c, err == nil)
			if err != nil {
				h.Log("erro", fmt.Sprintf("NÃO FOI POSSÍVEL RELIGAR %s: %v", c, err))
				h.Alert("container " + c + " ficou parado após o backup")
			} else {
				h.Log("info", "container "+c+" religado")
			}
			cancel()
		}
	}
	for _, c := range names {
		if !source.ValidName(c) {
			return restart, fmt.Errorf("nome de container inválido: %q", c)
		}
		running, err := e.Docker.IsRunning(ctx, c)
		if err != nil {
			return restart, fmt.Errorf("verificando container %s: %v", c, err)
		}
		if !running {
			// já estava parado: não para e, principalmente, não religa no final
			h.Log("info", "container "+c+" já estava parado; continuará parado")
			continue
		}
		if e.Docker.IsSelf(ctx, c) {
			return restart, fmt.Errorf("%s é o container do próprio painel e não pode ser parado durante o backup", c)
		}
		h.Log("info", "parando container "+c)
		if err := e.Journal.mark(c); err != nil {
			return restart, fmt.Errorf("anotando que %s vai parar: %v", c, err)
		}
		stopped = append(stopped, c)
		// A parada vai até o fim mesmo se o backup for cancelado: interromper só o
		// comando deixaria o Docker parando o container depois de ele ser religado.
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		err = e.Docker.Stop(sctx, c)
		cancel()
		if err != nil {
			return restart, fmt.Errorf("parando %s: %v", c, err)
		}
		if ctx.Err() != nil {
			return restart, ctx.Err()
		}
	}
	return restart, nil
}

type counter struct {
	w io.Writer
	n atomic.Int64
}

func (c *counter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n.Add(int64(n))
	return n, err
}

type lastBytes struct{ bytes.Buffer }

func (l *lastBytes) Write(p []byte) (int, error) {
	if l.Len() > 64<<10 {
		l.Next(l.Len() - 8<<10)
	}
	return l.Buffer.Write(p)
}

// String devolve as últimas linhas, sem os avisos do Docker ao baixar a imagem.
func (l *lastBytes) String() string {
	var out []string
	for _, s := range strings.Split(strings.ToValidUTF8(l.Buffer.String(), ""), "\n") {
		if s = strings.TrimSpace(s); s != "" && !dockerPull(s) {
			out = append(out, s)
		}
	}
	return strings.Join(out[max(0, len(out)-20):], "\n")
}

func dockerPull(s string) bool {
	for _, p := range []string{"Unable to find image", "Pulling from", "Pull complete", "Download complete", "Pulling fs layer", "Verifying Checksum", "Waiting", "Digest: sha256:", "Enter password for mongo user", "reading password from standard input", "Status: Downloaded", "Already exists"} {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}
