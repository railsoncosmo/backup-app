package fleet

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/engine"
)

func TestLimiteDeMensagens(t *testing.T) {
	h := NewHub(nil, nil)
	var logs, alerts, progress int
	var last string
	h.tasks["1"] = &task{server: "a", done: make(chan msg, 1), hooks: engine.Hooks{
		Log: func(_, s string) { logs++; last = s }, Alert: func(string) { alerts++ }, Progress: func(int64) { progress++ }}}
	c := &conn{server: "a", calls: map[string]chan msg{}}
	for range 3000 {
		h.receive(c, msg{T: "log", ID: "1", Text: "x"})
		h.receive(c, msg{T: "alert", ID: "1", Text: "x"})
		h.receive(c, msg{T: "progress", ID: "1", Data: encode(1)})
	}
	if logs != maxLogLines+1 || !strings.Contains(last, "mensagens demais") || alerts != maxAlerts || progress > 5 {
		t.Errorf("logs %d (%s), avisos %d, andamento %d", logs, last, alerts, progress)
	}
	if i := (Info{Hostname: strings.Repeat("x", 9999)}).short(); len(i.Hostname) != 100 {
		t.Error(len(i.Hostname))
	}
}

func TestEnvioGrandeDemaisESemDetalhes(t *testing.T) {
	b := setup(t)
	send := func(sink engine.Sink) (*upload, string) {
		pass, up, _ := b.hub.expect(context.Background(), "vps-loja", sink)
		req, _ := http.NewRequest("POST", b.srv.URL+UploadPath, strings.NewReader(strings.Repeat("x", 100)))
		req.Header.Set("Authorization", "Bearer "+pass)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusBadGateway {
			t.Error(res.StatusCode)
		}
		return up, string(body)
	}
	up, body := send(func(context.Context, io.Reader) error { return errors.New("Put https://conta-secreta/bucket") })
	if strings.Contains(body, "conta-secreta") || up.refused() == nil {
		t.Errorf("agente viu %q; painel: %v", body, up.refused())
	}
	b.hub.MaxUpload = 50
	up, _ = send(func(_ context.Context, r io.Reader) error { _, err := io.Copy(io.Discard, r); return err })
	if !errors.Is(up.refused(), errTooBig) {
		t.Error(up.refused())
	}
}

// Quem usa o painel vê o motivo real, e não a resposta genérica dada ao agente.
func TestMotivoRealNoPainel(t *testing.T) {
	b := setup(t)
	b.fail = errors.New("AccessDenied no bucket")
	b.agent(t, "vps-loja", b.token)
	until(t, "conectar", func() bool { return b.hub.Online("vps-loja") })
	b.release(t)
	out, _ := b.copy(context.Background())
	select {
	case o := <-out:
		if o.err == nil || !strings.Contains(o.err.Error(), "AccessDenied") {
			t.Error(o.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("não terminou")
	}
}
