package fleet

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/engine"
)

func TestPasse(t *testing.T) {
	b := setup(t)
	var got string
	sink := func(_ context.Context, r io.Reader) error {
		d, err := io.ReadAll(r)
		got = string(d)
		return err
	}
	send := func(method, pass, body string) int {
		t.Helper()
		req, _ := http.NewRequest(method, b.srv.URL+UploadPath, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+pass)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	pass, up, end := b.hub.expect(context.Background(), "vps-loja", sink)
	if _, err := up.check(&engine.Summary{}); err == nil {
		t.Error("aceitou sem receber nada")
	}
	for _, wrong := range []string{"", "errado", b.token} {
		if c := send("POST", wrong, "x"); c != 401 {
			t.Errorf("passe %q: %d", wrong, c)
		}
	}
	if c := send("POST", pass, "dados"); c != 200 || got != "dados" {
		t.Errorf("%d %q", c, got)
	}
	if c := send("POST", pass, "troca"); c != 401 || got != "dados" {
		t.Errorf("o passe valeu duas vezes: %d %q", c, got)
	}
	const sha = "bb1a4b9f9d7a7f2a3b5f4c6d8e9fa0b1c2d3e4f5061728394a5b6c7d8e9f0a1b"
	if _, err := up.check(&engine.Summary{Size: 5, SHA256: sha}); err == nil {
		t.Error("aceitou um resumo que não confere")
	}
	if s, err := up.check(&engine.Summary{Size: 5, SHA256: up.sum, Read: -3}); err != nil || s.Size != 5 || s.Read != 0 {
		t.Errorf("%+v %v", s, err)
	}
	end()
	if c := send("POST", pass, "x"); c != 401 {
		t.Errorf("depois do fim: %d", c)
	}
}

// Revogar corta um envio em andamento.
func TestRevogarNoMeio(t *testing.T) {
	b := setup(t)
	started := make(chan struct{})
	pass, up, end := b.hub.expect(context.Background(), "vps-loja", func(ctx context.Context, r io.Reader) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	pr, pw := io.Pipe()
	defer pw.Close()
	go func() {
		req, _ := http.NewRequest("POST", b.srv.URL+UploadPath, pr)
		req.Header.Set("Authorization", "Bearer "+pass)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	go pw.Write([]byte("x"))
	<-started
	b.hub.Kick("vps-loja")
	select {
	case <-up.done:
	case <-time.After(5 * time.Second):
		t.Fatal("o envio continuou")
	}
	end()
}
