package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestPastaDoJob(t *testing.T) {
	file := filepath.Join(t.TempDir(), "t.db")
	st, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	add := func(name, server string) Job {
		t.Helper()
		j := Job{Name: name, Type: TypePostgres, CronExpr: "0 2 * * *", KeepDays: 7, Server: server}
		if err := st.SaveJob(ctx, &j); err != nil {
			t.Fatal(err)
		}
		return j
	}
	a := add("Dump São João", "")
	if b, c, d := add("dump sao joao", ""), add("Dump São João!", "vps"), add("???", ""); a.Folder != "dump-sao-joao" || b.Folder != "dump-sao-joao-2" || c.Folder != "dump-sao-joao" || d.Folder != "backup" {
		t.Errorf("%q %q %q %q", a.Folder, b.Folder, c.Folder, d.Folder)
	}
	a.Name = "Outro nome"
	if err := st.SaveJob(ctx, &a); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetJob(ctx, a.ID); got.Folder != "dump-sao-joao" {
		t.Errorf("a pasta mudou com o nome: %q", got.Folder)
	}
	// Um job novo não herda a pasta de um excluído que deixou backups.
	id, _ := st.CreateRun(ctx, a.ID, a.Name, TriggerManual)
	if err := st.FinishRun(ctx, Run{ID: id, Status: StatusSuccess, File: "backups/x/dump-sao-joao/2026-12-26_1800.sql.gz"}); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteJob(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if e := add("Dump São João", ""); e.Folder != "dump-sao-joao-3" {
		t.Errorf("herdou a pasta: %q", e.Folder)
	}
	// Bancos de antes desta versão ganham a pasta ao abrir.
	if _, err := st.db.Exec(`ALTER TABLE jobs DROP COLUMN folder`); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if st, err = Open(file); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	jobs, err := st.ListJobs(ctx)
	seen := map[string]bool{}
	for _, j := range jobs {
		if k := j.Server + "/" + j.Folder; j.Folder == "" || seen[k] {
			t.Errorf("pasta repetida ou vazia: %q", k)
		} else {
			seen[k] = true
		}
	}
	if err != nil || len(jobs) != 4 {
		t.Errorf("%d jobs, %v", len(jobs), err)
	}
}
