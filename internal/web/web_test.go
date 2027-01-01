package web

import (
	"testing"
	"time"
)

// Garante que todos os templates embutidos compilam (erro aqui só apareceria ao subir o serviço).
func TestParseTemplates(t *testing.T) {
	pages, err := ParseTemplates(time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"login", "dashboard", "jobs", "job_form", "job", "runs", "run", "containers", "destination_form", "connection_delete", "profile", "connections", "container", "restore", "run_log", "two_factor"} {
		if pages[p] == nil {
			t.Errorf("template %q não carregado", p)
		}
	}
}
