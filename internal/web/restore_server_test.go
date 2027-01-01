package web

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/railsoncosmo/hub-backup/internal/dest"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

func TestComandosDeRestauracao(t *testing.T) {
	run := func(file string) store.Run {
		return store.Run{ID: 1, JobID: sql.NullInt64{Int64: 1, Valid: true}, File: "backups/vps/loja/" + file, DestinationID: 1}
	}
	job := func(typ string, sp store.JobSpec) store.Job { return store.Job{ID: 1, Type: typ, Spec: sp} }
	for _, c := range []struct {
		run     store.Run
		job     store.Job
		n       int
		unknown bool
		want    string
	}{
		{run("a.sql.gz"), job(store.TypePostgres, store.JobSpec{Container: "db", DBUser: "dono", DBName: "loja"}), 1, false, "docker cp loja_a.sql.gz db:/tmp/|-U dono -d loja'"},
		{run("a.sql.gz"), job(store.TypePostgres, store.JobSpec{Container: "db"}), 1, false, "-U postgres -d postgres'"},
		{run("a.sql.gz"), job(store.TypeMySQL, store.JobSpec{Container: "db"}), 1, false, "MYSQL_PWD="},
		{run("a.archive.gz"), job(store.TypeMongo, store.JobSpec{Container: "db"}), 1, false, "mongorestore"},
		{run("a.tar.gz"), job(store.TypeVolume, store.JobSpec{Volumes: []string{"v1", "v2"}}), 2, false, "-v v1:/destino|--strip-components=1 v2"},
		{run("a.sql.gz"), store.Job{}, 2, true, "psql|MYSQL_PWD=|CONTAINER"},                                             // job excluído
		{run("a.tar.gz"), job(store.TypePostgres, store.JobSpec{Container: "db"}), 1, true, "VOLUME:/destino"},           // o tipo mudou
		{run("a.sql.gz"), job(store.TypePostgres, store.JobSpec{Container: "x; id"}), 1, false, "docker exec CONTAINER"}, // nome estranho não vira comando
	} {
		d := restoreGuide(c.run, c.job)
		all := fmt.Sprint(d.Cmds)
		if len(d.Cmds) != c.n || d.Unknown != c.unknown {
			t.Errorf("%s: %+v", c.want, d)
		}
		for _, w := range strings.Split(c.want, "|") {
			if !strings.Contains(all, w) {
				t.Errorf("faltou %q em %s", w, all)
			}
		}
		for _, g := range d.Cmds { // no PowerShell, aspas duplas dentro das simples se perdem
			if in := strings.SplitN(g.Code, "'", 3); len(in) == 3 && strings.Contains(in[1], `"`) {
				t.Error(g.Code)
			}
		}
	}
}

// Excluir o job e o servidor não apaga os backups: continua dando para restaurá-los.
func TestComoRestaurar(t *testing.T) {
	s := accessServer(t)
	s.Cfg.Host = "painel"
	ctx := context.Background()
	d := dest.Decoded{Destination: store.Destination{Name: "Conta", Kind: store.DestS3}, Settings: dest.Settings{Bucket: "b-teste", Region: "sa-east-1", Path: "backups"},
		Secrets: dest.Secrets{AccessKeyID: "a", SecretAccessKey: "b"}}
	if err := s.Dest.Save(ctx, &d); err != nil {
		t.Fatal(err)
	}
	_ = s.Store.CreateServer(ctx, "vps-loja")
	job := store.Job{Name: "j", Type: store.TypeVolume, CronExpr: "0 2 * * *", KeepDays: 7, Server: "vps-loja", DestinationID: d.ID, Spec: store.JobSpec{Volumes: []string{"fotos"}}}
	if err := s.Store.SaveJob(ctx, &job); err != nil {
		t.Fatal(err)
	}
	add := func(file, status string) int64 {
		id, err := s.Store.CreateRun(ctx, job.ID, "j", store.TriggerManual)
		if err == nil {
			err = s.Store.FinishRun(ctx, store.Run{ID: id, Status: status, File: file, DestinationID: d.ID})
		}
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	ok, failed := add("backups/vps-loja/j/2026-12-26_1800.tar.gz", store.StatusSuccess), add("", store.StatusFailed)
	base, cookie := serve(t, s), sessionCookie+"="+testSession(t, s)
	get := func(p string) (int, string) {
		req, _ := http.NewRequest("GET", base+p, nil)
		req.Header.Set("Cookie", cookie)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	link := fmt.Sprintf("/runs/%d/restore", ok)
	for _, p := range []string{"/runs", fmt.Sprintf("/runs/%d", ok)} {
		if _, b := get(p); strings.Count(b, "/restore\"") != 1 || !strings.Contains(b, link) || !strings.Contains(b, `id="modal"`) {
			t.Errorf("%s: botão errado", p)
		}
	}
	if code, b := get(link); code != 200 || !strings.Contains(b, "-v fotos:/destino") || !strings.Contains(b, "<strong>vps-loja</strong>") || !strings.Contains(b, "scp j_2026-12-26_1800.tar.gz") {
		t.Errorf("guia: %d %s", code, b)
	}
	for _, p := range []string{fmt.Sprintf("/runs/%d/restore", failed), "/runs/999/restore", "/restore"} {
		if code, _ := get(p); code != 404 {
			t.Errorf("%s: %d", p, code)
		}
	}
	_ = s.Store.DeleteJob(ctx, job.ID)
	if err := s.Store.DeleteServer(ctx, "vps-loja"); err != nil {
		t.Fatal(err)
	}
	if code, b := get(link); code != 200 || !strings.Contains(b, "-v VOLUME:/destino") || !strings.Contains(b, "foi excluído") {
		t.Errorf("depois de excluir: %d %s", code, b)
	}
}
