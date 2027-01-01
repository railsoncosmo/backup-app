package executor

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/engine"
	"github.com/railsoncosmo/hub-backup/internal/source"
)

// Client é o que o agente usa no lugar do Docker.
type Client struct{ Socket string }

var errGone = errors.New("o executor deste servidor parou no meio")

// open envia o pedido. Quando ctx acabar, o executor é avisado para cancelar.
func (c Client) open(ctx context.Context, req request) (conn *net.UnixConn, cancel func(), err error) {
	raw, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "unix", c.Socket)
	if err != nil {
		return nil, nil, fmt.Errorf("o executor não está respondendo neste servidor (veja: journalctl -u hub-backup-executor): %w", err)
	}
	conn = raw.(*net.UnixConn)
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		conn.Close()
		return nil, nil, err
	}
	cancel = func() { _ = conn.CloseWrite() }
	context.AfterFunc(ctx, cancel)
	return conn, cancel, nil
}

func (c Client) ask(ctx context.Context, req request, out any) error {
	conn, _, err := c.open(ctx, req)
	if err != nil {
		return err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })() // aqui não há o que esperar
	kind, b, err := readFrame(conn)
	if err != nil || kind != frameEnd {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errGone
	}
	var e end
	if err := json.Unmarshal(b, &e); err != nil {
		return err
	}
	if e.Err != "" {
		return errors.New(e.Err)
	}
	if len(e.Data) == 0 {
		return nil
	}
	return json.Unmarshal(e.Data, out)
}

func (c Client) Info(ctx context.Context) (out Info, err error) {
	err = c.ask(ctx, request{Op: opInfo}, &out)
	return out, err
}

func (c Client) ListContainers(ctx context.Context) (out []source.Container, err error) {
	err = c.ask(ctx, request{Op: opContainers}, &out)
	return out, err
}

func (c Client) Inspect(ctx context.Context, name string) (*source.Details, error) {
	out := new(source.Details)
	return out, c.ask(ctx, request{Op: opInspect, Name: name}, out)
}

func (c Client) Usage(ctx context.Context, name string) (*source.Usage, error) {
	var w usageWire
	err := c.ask(ctx, request{Op: opUsage, Name: name}, &w)
	w.Usage.Written, w.Usage.Total = w.Written, w.Total
	return &w.Usage, err
}

// WatchContainers chama onChange a cada mudança, até ctx acabar.
func (c Client) WatchContainers(ctx context.Context, onChange func()) {
	for ctx.Err() == nil {
		if conn, _, err := c.open(ctx, request{Op: opWatch}); err == nil {
			for {
				kind, _, err := readFrame(conn)
				if err != nil || kind == frameEnd {
					break
				}
				onChange()
			}
			conn.Close()
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
			onChange() // pode ter mudado algo enquanto não estávamos ouvindo
		}
	}
}

// Copy faz o mesmo que engine.Engine.Copy, com a leitura do outro lado do socket.
// Se for cancelada, só volta depois de o executor terminar de arrumar tudo.
func (c Client) Copy(ctx context.Context, task engine.Task, h engine.Hooks, out engine.Sink) (*engine.Summary, error) {
	conn, cancel, err := c.open(ctx, request{Op: opCopy, Task: task})
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	pr, pw := io.Pipe()
	sent := make(chan error, 1)
	go func() {
		err := out(ctx, pr)
		if err != nil {
			cancel() // ninguém mais recebe: não adianta continuar lendo
		}
		pr.CloseWithError(io.ErrClosedPipe)
		sent <- err
	}()

	var e end
	var fail error // da leitura; quem recebe sabe por ela que o arquivo está incompleto
	r := bufio.NewReaderSize(conn, 128<<10)
	for done := false; !done; {
		kind, b, err := readFrame(r)
		if err != nil {
			fail = errGone
			break
		}
		switch kind {
		case frameData:
			_, _ = pw.Write(b)
		case frameProgress:
			var n int64
			if json.Unmarshal(b, &n) == nil {
				h.Progress(n)
			}
		case frameLog:
			var l logLine
			if json.Unmarshal(b, &l) == nil {
				h.Log(l.Level, l.Text)
			}
		case frameAlert:
			var text string
			if json.Unmarshal(b, &text) == nil {
				h.Alert(text)
			}
		case frameEnd:
			done = true
			if err := json.Unmarshal(b, &e); err != nil {
				fail = errGone
			} else if e.Err != "" && !e.Partial {
				fail = errors.New(e.Err)
			}
		}
	}
	if fail != nil {
		pw.CloseWithError(fail)
	} else {
		pw.Close()
	}
	serr := <-sent
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case fail != nil && (serr == nil || errors.Is(serr, fail)):
		return nil, fail
	case serr != nil:
		return nil, serr
	}
	sum := new(engine.Summary)
	if err := json.Unmarshal(e.Data, sum); err != nil {
		return nil, errGone
	}
	if e.Partial {
		return sum, engine.ErrPartial
	}
	return sum, nil
}
