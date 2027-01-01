package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSoODonoLeOBanco(t *testing.T) {
	p := filepath.Join(t.TempDir(), "b.db")
	if err := os.WriteFile(p, nil, 0o644); err != nil { // de uma versão anterior
		t.Fatal(err)
	}
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, f := range []string{p, p + "-wal", p + "-shm"} {
		if i, err := os.Stat(f); err != nil || i.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", f, i, err)
		}
	}
}
