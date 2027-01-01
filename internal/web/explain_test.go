package web

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/railsoncosmo/hub-backup/internal/store"
)

// Mensagens reais, como o runner as grava.
func TestExplain(t *testing.T) {
	job := store.Job{ID: 3, DestinationID: 7, Spec: store.JobSpec{Container: "loja-db"}}
	for raw, want := range map[string][2]string{
		"rclone lsjson: exit status 1: NoSuchBucket: The specified bucket does not exist":           {"bucket não existe", "/connections/7/edit"},
		"leitura dos volumes falhou: um arquivo mudou durante a cópia (short read)":                 {"mudou durante a cópia", "/jobs/3/edit"},
		"backup OK, mas a limpeza dos antigos falhou: exit status 1":                                {"O backup foi salvo", ""},
		"dump falhou: exit status 1: Error response from daemon: container cd4bc4b5 is not running": {"loja-db está parado", "/containers"},
		`Google Drive ainda não conectado: abra o destino e clique em "Conectar com Google"`:        {"não está conectado", "/connections/7/edit"},
		"backup OK, mas a retenção falhou: exit status 11":                                          {"O backup foi salvo", ""},
		"job sem destino: edite o job e escolha para onde enviar o backup":                          {"sem uma conexão", "/jobs/3/edit"},
		"algo nunca visto": {"não foi concluído", ""},
	} {
		p := explain(raw, job)
		if !strings.Contains(p.Title, want[0]) || p.URL != want[1] {
			t.Errorf("explain(%q) = %+v, quero %v", raw, *p, want)
		}
	}
	if explain("", job) != nil {
		t.Error("sem erro não há problema a explicar")
	}
}

func TestRunSteps(t *testing.T) {
	states := func(run store.Run, logs ...store.LogLine) string {
		var out []string
		for _, s := range runSteps(run, logs) {
			out = append(out, s.State)
		}
		return strings.Join(out, " ")
	}
	job := sql.NullInt64{Int64: 1, Valid: true}
	snap := store.LogLine{Level: "info", Msg: "arquivo guardado: a/b.sql.gz: 1 B"}
	for _, c := range []struct{ got, want string }{
		{states(store.Run{JobID: job, Status: store.StatusQueued}), "current todo todo todo"},
		{states(store.Run{JobID: job, Status: store.StatusRunning}), "done current todo todo"},
		{states(store.Run{JobID: job, Status: store.StatusRunning}, snap), "done done current todo"},
		{states(store.Run{JobID: job, Status: store.StatusFailed}), "done failed todo todo"},
		{states(store.Run{JobID: job, Status: store.StatusSuccess}), "done done done done"},
	} {
		if c.got != c.want {
			t.Errorf("passos = %q, quero %q", c.got, c.want)
		}
	}
}
