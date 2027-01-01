package engine

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/source"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

// parkDocker guarda o estado de cada container num arquivo.
func parkDocker(t *testing.T) (source.Docker, string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "docker")
	script := `#!/bin/sh
cd ` + dir + `
for last in "$@"; do :; done
case "$1" in
 inspect) [ -e "$last" ] || { echo "Error: No such object: $last" >&2; exit 1; }; cat "$last" ;;
 stop) [ ! -e NAOPARA ] || exit 1; echo false > "$last" ;;
 start) echo "$last" >> ligados; [ -e "$last" ] && [ ! -e NAOLIGA ] || exit 1; echo true > "$last" ;;
 run) echo conteudo ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return source.Docker{Bin: bin}, dir
}

func put(t *testing.T, file, content string) {
	t.Helper()
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAnotaOQueParou(t *testing.T) {
	d, dir := parkDocker(t)
	j := &Journal{Dir: filepath.Join(dir, "parados")}
	task := Task{Type: store.TypeVolume, Spec: store.JobSpec{Volumes: []string{"v"}, StopContainers: []string{"app"}}}
	var during []string
	sink := func(_ context.Context, r io.Reader) error {
		list, _ := os.ReadDir(j.Dir)
		for _, f := range list {
			during = append(during, f.Name())
		}
		if p := j.pending(); len(p) != 0 {
			t.Errorf("Recover mexeria no que a cópia parou: %v", p)
		}
		_, err := io.Copy(io.Discard, r)
		return err
	}
	put(t, filepath.Join(dir, "app"), "true")
	if _, err := (Engine{Docker: d, Journal: j}).Copy(context.Background(), task, quiet, sink); err != nil {
		t.Fatal(err)
	}
	if strings.Join(during, " ") != "app.parado" || len(j.pending()) != 0 {
		t.Errorf("durante: %v, depois: %v", during, j.pending())
	}
	// Não religou: a anotação fica para a próxima vez que o programa abrir.
	put(t, filepath.Join(dir, "NAOLIGA"), "")
	_, _ = (Engine{Docker: d, Journal: j}).Copy(context.Background(), task, quiet, func(_ context.Context, r io.Reader) error { _, err := io.Copy(io.Discard, r); return err })
	if got := j.pending(); len(got) != 1 {
		t.Errorf("deveria continuar anotado: %v", got)
	}
	// Sem conseguir anotar, não para nada.
	put(t, filepath.Join(dir, "app"), "true")
	put(t, filepath.Join(dir, "arquivo"), "")
	if _, err := (Engine{Docker: d, Journal: &Journal{Dir: filepath.Join(dir, "arquivo")}}).Copy(context.Background(), task, quiet, sink); err == nil {
		t.Error("parou sem anotar")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "app")); string(b) != "true" {
		t.Errorf("container: %s", b)
	}
}

func TestReligaDepoisDeUmaQueda(t *testing.T) {
	d, dir := parkDocker(t)
	j := &Journal{Dir: filepath.Join(dir, "parados"), Settle: 30 * time.Millisecond}
	for _, n := range []string{"app", "removido", "velho"} {
		if err := j.mark(n); err != nil {
			t.Fatal(err)
		}
	}
	j = &Journal{Dir: j.Dir, Settle: j.Settle} // o programa abriu de novo
	put(t, filepath.Join(dir, "app"), "false")
	put(t, filepath.Join(dir, "velho"), "false")
	old := time.Now().Add(-8 * 24 * time.Hour)
	_ = os.Chtimes(j.path("velho"), old, old)
	put(t, filepath.Join(j.Dir, "--rm.parado"), "")

	alerts := make(chan string, 5)
	j.Recover(context.Background(), d, t.Logf, func(c string) { alerts <- c })
	if b, _ := os.ReadFile(filepath.Join(dir, "app")); strings.TrimSpace(string(b)) != "true" {
		t.Errorf("deveria religar antes de voltar: %s", b)
	}
	// Uma parada pedida antes da queda só termina agora.
	put(t, filepath.Join(dir, "app"), "false\n")
	for i := 0; i < 200 && len(j.pending()) > 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "app")); strings.TrimSpace(string(b)) != "true" || len(j.pending()) != 0 || len(alerts) != 0 {
		t.Errorf("app %s, pendentes %v, alertas %d", b, j.pending(), len(alerts))
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "velho")); strings.TrimSpace(string(b)) != "false" {
		t.Error("religou um container parado há mais de 7 dias")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "ligados")); strings.Contains(string(b), "--rm") {
		t.Error("nome inválido chegou ao docker")
	}

	put(t, filepath.Join(dir, "NAOLIGA"), "")
	put(t, filepath.Join(dir, "app"), "false")
	_ = j.mark("app")
	j = &Journal{Dir: j.Dir, Settle: j.Settle}
	j.Recover(context.Background(), d, t.Logf, func(c string) { alerts <- c })
	select {
	case c := <-alerts:
		if c != "app" {
			t.Error(c)
		}
	case <-time.After(5 * time.Second):
		t.Error("sem alerta")
	}
}
