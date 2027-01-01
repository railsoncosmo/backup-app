// Package executor separa o agente do Docker. O acesso ao Docker equivale a root,
// então ele fica num processo à parte, sem rede, que só o agente alcança, por um
// socket local. O executor lista, mede e copia; apagar, alterar e rodar comandos
// não existem aqui. Um agente invadido só consegue pedir o que está em handle.
package executor

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"sync"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/engine"
	"github.com/railsoncosmo/hub-backup/internal/source"
)

// Um pedido por conexão: uma linha JSON, respondida em quadros (tipo, tamanho,
// conteúdo). Fechar o lado do pedido cancela, e os quadros seguem até o fim.
type request struct {
	Op   string      `json:"op"`
	Name string      `json:"name,omitempty"` // container
	Task engine.Task `json:"task"`
}

const (
	opInfo       = "info"
	opContainers = "containers"
	opInspect    = "inspect"
	opUsage      = "usage"
	opWatch      = "watch"
	opCopy       = "copy"

	frameData     = 'd' // pedaço do arquivo
	frameProgress = 'p'
	frameLog      = 'l'
	frameAlert    = 'a'
	frameChanged  = 'c'
	frameEnd      = 'e' // sempre o último

	maxRequest = 64 << 10
	maxFrame   = 16 << 20
	maxConns   = 16
)

type end struct {
	Err     string          `json:"err,omitempty"`
	Partial bool            `json:"partial,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type logLine struct{ Level, Text string }

// Info descreve o Docker desta máquina.
type Info struct {
	Docker  string `json:"docker"`   // versão; vazio = não respondeu
	CanStop bool   `json:"can_stop"` // pode parar containers durante a cópia
}

type usageWire struct {
	source.Usage
	Written int64
	Total   int64
}

type Server struct {
	Engine    engine.Engine
	AllowStop bool          // parar containers durante a cópia só com permissão do dono do servidor
	Stall     time.Duration // desiste se o agente parar de receber; zero = 10 min

	copying chan struct{} // uma cópia por vez
}

// Listen abre o socket. Quem o alcança é definido pela pasta e pelo grupo dele.
func Listen(path string) (net.Listener, error) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	return l, os.Chmod(path, 0o660)
}

// Serve atende até ctx acabar; então cancela o que estiver em andamento e espera
// os containers parados serem religados.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	s.copying = make(chan struct{}, 1)
	defer context.AfterFunc(ctx, func() { l.Close() })()
	var wg sync.WaitGroup
	defer wg.Wait()
	conns := make(chan struct{}, maxConns)
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case conns <- struct{}{}:
		default:
			c.Close()
			continue
		}
		wg.Go(func() {
			defer func() { c.Close(); <-conns }()
			s.serve(ctx, c)
		})
	}
}

func (s *Server) serve(ctx context.Context, c net.Conn) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	var req request
	if err := json.NewDecoder(io.LimitReader(c, maxRequest)).Decode(&req); err != nil {
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	go func() {
		_, _ = io.Copy(io.Discard, c)
		cancel()
	}()

	out := &frames{c: c, stall: s.Stall, cancel: cancel}
	if out.stall == 0 {
		out.stall = 10 * time.Minute
	}
	data, err := s.handle(ctx, req, out)
	e := end{Partial: errors.Is(err, engine.ErrPartial)}
	if err != nil {
		e.Err = err.Error()
	}
	if data != nil {
		e.Data, _ = json.Marshal(data)
	}
	b, _ := json.Marshal(e)
	_ = out.write(frameEnd, b)
}

// handle é tudo o que o executor sabe fazer. Os nomes são validados em source.
func (s *Server) handle(ctx context.Context, req request, out *frames) (any, error) {
	d := s.Engine.Docker
	if req.Op != opCopy && req.Op != opWatch {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, 30*time.Second)
		defer stop()
	}
	switch req.Op {
	case opInfo:
		return Info{Docker: d.Version(ctx), CanStop: s.AllowStop}, nil
	case opContainers:
		return d.ListContainers(ctx)
	case opInspect:
		return d.Inspect(ctx, req.Name)
	case opUsage:
		u, err := d.Usage(ctx, req.Name)
		if err != nil {
			return nil, err
		}
		return usageWire{Usage: *u, Written: u.Written, Total: u.Total}, nil
	case opWatch:
		d.WatchContainers(ctx, func() { _ = out.write(frameChanged, nil) })
		return nil, ctx.Err()
	case opCopy:
		return s.copy(ctx, req.Task, out)
	}
	return nil, fmt.Errorf("operação desconhecida: %q", req.Op)
}

func (s *Server) copy(ctx context.Context, task engine.Task, out *frames) (any, error) {
	if len(task.Spec.StopContainers) > 0 && !s.AllowStop {
		return nil, errors.New("este servidor não permite parar containers. Para permitir, reinstale o agente com --permitir-parada no fim do comando")
	}
	select {
	case s.copying <- struct{}{}:
		defer func() { <-s.copying }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	log.Printf("cópia iniciada: %q %q %q", task.Type, task.Spec.Container, task.Spec.Volumes)
	sum, err := s.Engine.Copy(ctx, task, engine.Hooks{
		Progress: func(n int64) { _ = out.json(frameProgress, n) },
		Log:      func(level, text string) { _ = out.json(frameLog, logLine{level, text}) },
		Alert:    func(text string) { _ = out.json(frameAlert, text) },
	}, func(_ context.Context, r io.Reader) error {
		buf := make([]byte, 64<<10)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				if werr := out.write(frameData, buf[:n]); werr != nil {
					return werr
				}
			}
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return err
			}
		}
	})
	if err != nil {
		log.Printf("cópia terminou com erro: %v", err)
	}
	if sum == nil {
		return nil, err
	}
	return sum, err
}

type frames struct {
	mu     sync.Mutex
	c      net.Conn
	stall  time.Duration
	cancel func()
}

func (f *frames) json(kind byte, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return f.write(kind, b)
}

func (f *frames) write(kind byte, b []byte) error {
	if len(b) > maxFrame {
		return errors.New("resposta grande demais")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = f.c.SetWriteDeadline(time.Now().Add(f.stall))
	head := binary.BigEndian.AppendUint32([]byte{kind}, uint32(len(b)))
	if _, err := f.c.Write(head); err != nil {
		f.cancel()
		return err
	}
	if _, err := f.c.Write(b); err != nil {
		f.cancel()
		return err
	}
	return nil
}

func readFrame(r io.Reader) (kind byte, b []byte, err error) {
	var head [5]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(head[1:])
	if n > maxFrame {
		return 0, nil, errors.New("resposta grande demais")
	}
	b = make([]byte, n)
	_, err = io.ReadFull(r, b)
	return head[0], b, err
}
