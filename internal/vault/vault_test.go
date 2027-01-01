package vault_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/vault"
	"github.com/railsoncosmo/hub-backup/internal/vault/vaulttest"
)

func TestGuardaLeERemove(t *testing.T) {
	a, ctx, tg := vaulttest.New(t), context.Background(), vaulttest.Target()
	if err := a.Vault.Test(ctx, tg); err != nil {
		t.Fatal(err)
	}
	if left := a.Files("backups"); len(left) != 0 {
		t.Errorf("o teste deixou %v", left)
	}
	if n, err := a.Vault.Upload(ctx, tg, "backups/x/a.gz", strings.NewReader("12345")); n != 5 || err != nil {
		t.Fatal(n, err)
	}
	if err := a.Vault.Move(ctx, tg, "backups/x/a.gz", "backups/x/b.gz"); err != nil {
		t.Fatal(err)
	}
	if f, err := a.Vault.Stat(ctx, tg, "backups/x/b.gz"); err != nil || f == nil || f.Size != 5 {
		t.Errorf("%+v %v", f, err)
	}
	if f, err := a.Vault.Stat(ctx, tg, "backups/nada/b.gz"); err != nil || f != nil {
		t.Errorf("inexistente: %+v %v", f, err)
	}
	var b bytes.Buffer
	if err := a.Vault.Read(ctx, tg, "backups/x/b.gz", &b); err != nil || b.String() != "12345" {
		t.Errorf("%q %v", b.String(), err)
	}
	if strings.Contains(a.Calls(), "senha-que-nao-pode-vazar") {
		t.Error("credencial na linha de comando")
	}
	if left, _ := filepath.Glob(filepath.Join(a.Vault.TmpDir, "*")); len(left) > 0 {
		t.Errorf("sobraram credenciais: %v", left)
	}
}

// Dados que param no meio, por erro ou cancelamento, não viram arquivo.
func TestEnvioInterrompido(t *testing.T) {
	a, tg := vaulttest.New(t), vaulttest.Target()
	boom := errors.New("quebrou")
	if _, err := a.Vault.Upload(context.Background(), tg, "backups/x/a.gz", io.MultiReader(strings.NewReader("123"), errReader{boom})); !errors.Is(err, boom) {
		t.Errorf("erro: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	pr, pw := io.Pipe()
	defer pr.Close()
	go pw.Write([]byte("123"))
	if _, err := a.Vault.Upload(ctx, tg, "backups/x/b.gz", pr); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("cancelado: %v", err)
	}
	if left := a.Files("backups/x"); len(left) != 0 {
		t.Errorf("sobrou %v", left)
	}
	t.Setenv("FALHA", "rcat")
	pr2, _ := io.Pipe() // quem gera os dados está parado: o erro da conta precisa aparecer mesmo assim
	if _, err := a.Vault.Upload(context.Background(), tg, "backups/x/c.gz", pr2); err == nil || !strings.Contains(err.Error(), "AccessDenied") {
		t.Errorf("recusado: %v", err)
	}
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

func TestValidPath(t *testing.T) {
	for p, ok := range map[string]bool{"backups/vps/x/2026-12-26_1800.sql.gz": true, "a": true, "": false, "../x": false, "a/../b": false, "a//b": false, "/a": false, "--config=x": false, "a b": false, "a/.": false} {
		if vault.ValidPath(p) != ok {
			t.Errorf("%q", p)
		}
	}
}
