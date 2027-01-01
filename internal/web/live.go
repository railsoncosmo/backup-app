package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/railsoncosmo/hub-backup/internal/events"
)

// Tempo real: o WebSocket só avisa O QUE mudou. O navegador então busca a
// própria página (com o cabeçalho X-Live) e troca os trechos marcados com
// data-live. Assim o HTML continua sendo montado num lugar só, no servidor.

const (
	livePing         = 30 * time.Second
	liveWriteTimeout = 10 * time.Second
)

// isLive: a requisição é uma atualização de trechos, não uma navegação.
func isLive(r *http.Request) bool { return r.Header.Get("X-Live") == "1" }

// ws entrega os eventos ao navegador. A autenticação é a do painel
// (requireAuth) e o Accept recusa conexões abertas por outros sites.
func (s *Server) ws(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return // Accept já respondeu
	}
	defer c.CloseNow()
	ch, cancel := s.Runner.Events.Subscribe()
	defer cancel()

	ctx := c.CloseRead(r.Context()) // o navegador não envia nada; termina quando ele sai
	ping := time.NewTicker(livePing)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-ch:
			if !ok {
				c.Close(websocket.StatusTryAgainLater, "reconecte")
				return
			}
			b, _ := json.Marshal(e)
			wctx, done := context.WithTimeout(ctx, liveWriteTimeout)
			err := c.Write(wctx, websocket.MessageText, b)
			done()
			if err != nil {
				return
			}
		case <-ping.C:
			// a sessão pode vencer ou ser encerrada com a página aberta
			if _, err := s.session(r); err != nil {
				c.Close(websocket.StatusPolicyViolation, "sessão expirada")
				return
			}
			pctx, done := context.WithTimeout(ctx, liveWriteTimeout)
			err := c.Ping(pctx)
			done()
			if err != nil {
				return
			}
		}
	}
}

// announce avisa as telas abertas depois de cada ação feita em jobs ou destinos.
func (s *Server) announce(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		if r.Method != http.MethodPost {
			return
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/jobs"):
			s.Runner.Events.Publish(events.Event{Type: events.TypeJob})
		case strings.HasPrefix(r.URL.Path, "/connections"):
			s.Runner.Events.Publish(events.Event{Type: events.TypeDest})
		case strings.HasPrefix(r.URL.Path, "/servers"):
			s.Runner.Events.Publish(events.Event{Type: events.TypeServer})
		}
	})
}
