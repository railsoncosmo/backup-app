package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/railsoncosmo/hub-backup/internal/events"
	"github.com/railsoncosmo/hub-backup/internal/runner"
)

func liveServer(t *testing.T) (*Server, string) {
	t.Helper()
	s := accessServer(t)
	s.Runner = &runner.Runner{Events: events.NewHub()}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return s, "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
}

func dial(t *testing.T, url string, h http.Header) (*websocket.Conn, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: h})
	return c, err
}

func TestWSEntregaEventos(t *testing.T) {
	s, url := liveServer(t)
	c, err := dial(t, url, http.Header{"Cookie": {sessionCookie + "=" + testSession(t, s)}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// a inscrição acontece logo após o handshake: publica até chegar
	go func() {
		for ctx.Err() == nil {
			s.Runner.Events.Publish(events.Event{Type: events.TypeRun, RunID: 9, Phase: events.PhaseStarted})
			time.Sleep(20 * time.Millisecond)
		}
	}()
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var e events.Event
	if json.Unmarshal(b, &e); e.RunID != 9 || e.Phase != events.PhaseStarted {
		t.Errorf("evento = %s", b)
	}
}

func TestWSExigeSessaoEMesmaOrigem(t *testing.T) {
	s, url := liveServer(t)
	if c, err := dial(t, url, nil); err == nil {
		c.CloseNow()
		t.Error("conectou sem sessão")
	}
	h := http.Header{"Cookie": {sessionCookie + "=" + testSession(t, s)}, "Origin": {"https://outro.example"}}
	if c, err := dial(t, url, h); err == nil {
		c.CloseNow()
		t.Error("conectou a partir de outro site")
	}
}
