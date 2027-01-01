package engine

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/source"
	"github.com/railsoncosmo/hub-backup/internal/store"
	"github.com/railsoncosmo/hub-backup/internal/vault/vaulttest"
)

var quiet = Hooks{Progress: func(int64) {}, Log: func(string, string) {}, Alert: func(string) {}}

// Cancelar durante a parada do container: só pode religar depois de ela terminar.
func TestCancelarDuranteAParada(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "docker")
	script := "#!/bin/sh\ncase \"$1\" in\n inspect) echo true ;;\n stop) touch " + dir + "/parando; sleep 0.5; echo parou >> " + dir + "/ordem ;;\n start) echo ligou >> " + dir + "/ordem ;;\n run) echo copiou >> " + dir + "/ordem ;;\nesac\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { // cancela só depois de a parada começar
		for ctx.Err() == nil {
			if _, err := os.Stat(filepath.Join(dir, "parando")); err == nil {
				cancel()
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	_, err := Engine{Docker: source.Docker{Bin: bin}}.Copy(ctx, Task{Type: store.TypeVolume, Spec: store.JobSpec{Volumes: []string{"v"}, StopContainers: []string{"c"}}},
		quiet, func(context.Context, io.Reader) error { return nil })
	if err == nil {
		t.Error("cancelado, mas deu certo")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "ordem")); string(b) != "parou\nligou\n" {
		t.Errorf("ordem: %q", b)
	}
}

func TestCopy(t *testing.T) {
	a := vaulttest.New(t)
	e := Engine{Docker: source.Docker{Bin: a.Bin}}
	vol := Task{Type: store.TypeVolume, Spec: store.JobSpec{Volumes: []string{"v"}}}
	db := Task{Type: store.TypePostgres, Spec: store.JobSpec{Container: "banco"}}
	var got string
	var rerr error
	read := func(_ context.Context, r io.Reader) error {
		gz, err := gzip.NewReader(r)
		if err != nil {
			rerr = err
			return err
		}
		var b []byte
		b, rerr = io.ReadAll(gz)
		got = string(b)
		return rerr
	}
	sum, err := e.Copy(context.Background(), db, quiet, read)
	if err != nil || !strings.HasSuffix(got, "FIM;\n") || sum.Read != int64(len(got)) || sum.Size == 0 || len(sum.SHA256) != 64 {
		t.Errorf("%+v %v %q", sum, err, got)
	}
	// Quem recebe precisa ver a falha, e não um fim de arquivo normal.
	t.Setenv("DUMP_FAIL", "1")
	if _, err = e.Copy(context.Background(), db, quiet, read); err == nil || !strings.Contains(err.Error(), "conexão perdida") || rerr == nil {
		t.Errorf("dump quebrado: %v, lido com %v", err, rerr)
	}
	for mode, want := range map[string]func(*Summary, error) bool{
		"":         func(s *Summary, err error) bool { return s != nil && err == nil },
		"parcial":  func(s *Summary, err error) bool { return s != nil && errors.Is(err, ErrPartial) },
		"encolheu": func(s *Summary, err error) bool { return s == nil && err != nil },
	} {
		t.Setenv("TAR", mode)
		if s, err := e.Copy(context.Background(), vol, quiet, read); !want(s, err) {
			t.Errorf("volume %q: %+v %v", mode, s, err)
		}
	}
	if !strings.Contains(a.Calls(), "run --rm --log-driver none") {
		t.Error("o Docker guardaria no log uma cópia dos dados")
	}
	t.Setenv("DUMP_FAIL", "")
	refused := errors.New("conta sem espaço")
	if _, err := e.Copy(context.Background(), db, quiet, func(context.Context, io.Reader) error { return refused }); !errors.Is(err, refused) {
		t.Errorf("destino recusou: %v", err)
	}
	if _, err := e.Copy(context.Background(), Task{Type: store.TypeVolume, Spec: store.JobSpec{Volumes: []string{"--privileged"}}}, quiet, read); err == nil {
		t.Error("nome de volume virou opção")
	}
}
