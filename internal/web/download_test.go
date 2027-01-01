package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/config"
	"github.com/railsoncosmo/hub-backup/internal/dest"
	"github.com/railsoncosmo/hub-backup/internal/secret"
	"github.com/railsoncosmo/hub-backup/internal/store"
	"github.com/railsoncosmo/hub-backup/internal/vault/vaulttest"
)

func TestDownload(t *testing.T) {
	dir, ctx := t.TempDir(), context.Background()
	acc := vaulttest.New(t)
	st, err := store.Open(filepath.Join(dir, "b.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	box, _ := secret.New(strings.Repeat("ab", 32))
	s := &Server{Store: st, Vault: acc.Vault, Dest: &dest.Service{Store: st, Box: box}, Cfg: &config.Config{Location: time.UTC}}
	d := dest.Decoded{Destination: store.Destination{Name: "c", Kind: store.DestS3}, Settings: dest.Settings{Bucket: "bucket", Path: "backups"}}
	if err := s.Dest.Save(ctx, &d); err != nil {
		t.Fatal(err)
	}
	run := func(snap string) string {
		id, err := st.CreateRun(ctx, 0, "Dump São João", store.TriggerManual)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.FinishRun(ctx, store.Run{ID: id, Status: store.StatusSuccess, File: snap, DestinationID: d.ID}); err != nil {
			t.Fatal(err)
		}
		return "/runs/" + string(rune('0'+id)) + "/download"
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /runs/{id}/download", s.runDownload)
	srv := httptest.NewUnstartedServer(mux)
	srv.Config.ReadTimeout, srv.Config.WriteTimeout = 200*time.Millisecond, 300*time.Millisecond
	srv.Start()
	defer srv.Close()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	const file = "backups/vps/dump-sao-joao/2026-12-24_1800.sql.gz"
	acc.Put(t, "bucket/"+file, "0123456789")
	t.Setenv("LENTO", "0.4") // mais que os limites do servidor

	res, err := c.Get(srv.URL + run(file) + "?t=x1")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(res.Body)
	if err != nil || string(body) != "0123456789" || res.ContentLength != 10 {
		t.Errorf("corpo %q (%d), erro %v", body, res.ContentLength, err)
	}
	if cd := res.Header.Get("Content-Disposition"); cd != `attachment; filename="dump-sao-joao_2026-12-24_1800.sql.gz"` {
		t.Error(cd)
	}
	if !strings.Contains(res.Header.Get("Set-Cookie"), "bk_download=x1") {
		t.Error("faltou avisar que o download começou")
	}
	for what, f := range map[string]string{"removido": "backups/vps/x/2026-12-01_1800.sql.gz", "sem backup": "", "formato antigo": "abc12345", "fora da pasta": "../../etc/passwd"} {
		if res, err = c.Get(srv.URL + run(f)); err != nil || res.StatusCode != http.StatusSeeOther {
			t.Errorf("%s: %v %v", what, res, err)
		}
	}
}
