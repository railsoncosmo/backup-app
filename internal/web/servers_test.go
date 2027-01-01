package web

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/auth"
	"github.com/railsoncosmo/hub-backup/internal/fleet"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

func TestCadastroDeServidor(t *testing.T) {
	s := accessServer(t)
	s.Cfg.DataDir, s.Cfg.Listen = t.TempDir(), "127.0.0.1:8081"
	s.Fleet = fleet.NewHub(s.Store, s.Runner.Events)
	base := serve(t, s)
	cookie := sessionCookie + "=" + testSession(t, s)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	do := func(method, path string, form url.Values) (int, string) {
		req, _ := http.NewRequest(method, base+path, strings.NewReader(form.Encode()))
		req.Header.Set("Cookie", cookie)
		req.Header.Set("Origin", base)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	for _, bad := range []string{"", "new", "---", strings.Repeat("a", 60)} {
		if code, _ := do("POST", "/servers", url.Values{"name": {bad}}); code != 400 {
			t.Errorf("nome %q: %d", bad, code)
		}
	}
	if code, body := do("POST", "/servers", url.Values{"name": {"VPS São João"}}); code != 303 {
		t.Fatalf("criar: %d %s", code, body)
	}
	_, body := do("GET", "/servers/vps-sao-joao", nil)
	code := s.servers.codes["vps-sao-joao"]
	if code == "" || !strings.Contains(body, code) || !strings.Contains(body, "ssh -R") || !strings.Contains(body, "Aguardando") {
		t.Fatalf("página do comando:\n%s", body)
	}

	dir, ctx := t.TempDir(), context.Background()
	if _, err := fleet.Enroll(ctx, base, "inventado", dir); err == nil {
		t.Error("código inventado aceito")
	}
	id, err := fleet.Enroll(ctx, base, code, dir)
	if err != nil || id.Name != "vps-sao-joao" {
		t.Fatalf("cadastro: %+v %v", id, err)
	}
	if st, _ := os.Stat(filepath.Join(dir, "agent.json")); st.Mode().Perm() != 0o600 {
		t.Errorf("permissão da identidade: %v", st.Mode())
	}
	if _, err := fleet.Enroll(ctx, base, code, dir); err == nil {
		t.Error("código usado duas vezes")
	}
	if _, err := s.Store.ServerByToken(ctx, auth.Digest(id.Token)); err != nil {
		t.Errorf("token: %v", err)
	}
	old := auth.NewToken()
	_ = s.Store.SetServerCode(ctx, "vps-sao-joao", auth.Digest(old), time.Now().Add(-time.Second))
	if _, err := fleet.Enroll(ctx, base, old, dir); err == nil {
		t.Error("código vencido aceito")
	}

	job := store.Job{Name: "j", Type: store.TypeVolume, CronExpr: "0 2 * * *", KeepDays: 7, Server: "vps-sao-joao"}
	if err := s.Store.SaveJob(ctx, &job); err != nil {
		t.Fatal(err)
	}
	do("POST", "/servers/vps-sao-joao/delete", nil)
	if _, err := s.Store.GetServer(ctx, "vps-sao-joao"); err != nil {
		t.Error("excluiu um servidor com backups configurados")
	}
	for _, p := range []string{"/servers", "/servers/new", "/servers/vps-sao-joao", "/containers?servidor=vps-sao-joao"} {
		if code, body := do("GET", p, nil); code != 200 || !strings.Contains(body, "</html>") {
			t.Errorf("%s: %d", p, code)
		}
	}
	do("POST", "/servers/vps-sao-joao/revoke", nil)
	if _, err := s.Store.ServerByToken(ctx, auth.Digest(id.Token)); err == nil {
		t.Error("token vale depois de revogado")
	}
	_ = s.Store.DeleteJob(ctx, job.ID)
	do("POST", "/servers/vps-sao-joao/delete", nil)
	if _, err := s.Store.GetServer(ctx, "vps-sao-joao"); err == nil {
		t.Error("não excluiu")
	}
}

func TestServidoresExigemSessao(t *testing.T) {
	base := serve(t, accessServer(t))
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, p := range []string{"/servers", "/servers/x"} {
		resp, err := client.Get(base + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == 200 {
			t.Errorf("%s abriu sem sessão", p)
		}
	}
}

func TestInstaladorEProgramas(t *testing.T) {
	s := accessServer(t)
	s.Cfg.DataDir = t.TempDir()
	base := serve(t, s)
	get := func(p string) (int, []byte) {
		resp, err := http.Get(base + p)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}
	_ = os.MkdirAll(s.Cfg.AgentsDir(), 0o700)
	_ = os.WriteFile(filepath.Join(s.Cfg.AgentsDir(), "hub-backup-linux-amd64"), []byte("programa"), 0o644)
	if code, b := get("/agent/bin/linux-amd64"); code != 200 || string(b) != "programa" {
		t.Errorf("programa: %d %q", code, b)
	}
	for _, p := range []string{"/agent/bin/linux-x", "/agent/bin/..%2f..%2fb.db", "/agent/bin/darwin-amd64"} {
		if code, _ := get(p); code != 404 {
			t.Errorf("%s: %d", p, code)
		}
	}
	_, script := get("/agent/install.sh")
	_, sum := s.agentBinary("amd64")
	if len(sum) != 64 || !bytes.Contains(script, []byte(`SUM="`+sum+`"`)) {
		t.Errorf("resumo ausente no instalador")
	}
	cmd := exec.Command("sh", "-n")
	cmd.Stdin = bytes.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("instalador inválido: %v %s", err, out)
	}
}
