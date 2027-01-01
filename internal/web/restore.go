package web

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/railsoncosmo/hub-backup/internal/source"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

// Como restaurar: os comandos de um backup, com o arquivo e o container já preenchidos.

type guideCmd struct{ Label, Code string }

type restoreData struct {
	Run     store.Run
	File    string // nome do arquivo baixado
	Where   string // máquina do container
	Send    string // comando para levar o arquivo a outro servidor
	Cmds    []guideCmd
	Volume  bool
	Notes   []string
	Unknown bool // o job foi excluído: faltam os nomes nos comandos
}

func (s *Server) runRestore(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	run, err := s.Store.GetRun(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) || err == nil && !run.Stored() {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	job, err := s.Store.GetJob(r.Context(), run.JobID.Int64)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, err)
		return
	}
	d := restoreGuide(run, job)
	d.Where = cmp.Or(run.Server, s.Cfg.Host)
	s.render(w, r, "restore", page{Title: "Como restaurar", Data: d})
}

// restoreGuide monta os comandos. job vazio = já excluído.
func restoreGuide(run store.Run, job store.Job) restoreData {
	d := restoreData{Run: run, File: downloadName(run)}
	if run.Server != "" {
		d.Send = "scp " + d.File + " USUARIO@IP-DO-SERVIDOR:"
	}
	_, ext, _ := strings.Cut(path.Base(run.File), ".")
	ext = "." + ext
	kinds := []string{job.Type}
	if job.ID == 0 || source.Ext(job.Type) != ext {
		job, d.Unknown = store.Job{}, true
		switch ext {
		case ".sql.gz":
			kinds = []string{store.TypePostgres, store.TypeMySQL}
		case ".archive.gz":
			kinds = []string{store.TypeMongo}
		default:
			kinds = []string{store.TypeVolume}
		}
	}
	for _, k := range kinds {
		cmds, note := restoreCommands(k, job.Spec, d.File)
		if len(kinds) > 1 {
			cmds[0].Label = map[string]string{store.TypePostgres: "PostgreSQL", store.TypeMySQL: "MySQL e MariaDB"}[k]
		}
		d.Cmds = append(d.Cmds, cmds...)
		if note != "" {
			d.Notes = append(d.Notes, note)
		}
		d.Volume = k == store.TypeVolume
	}
	return d
}

// restoreCommands: do arquivo de volta ao container. A descompactação acontece dentro
// dele, e os comandos servem igual para macOS, Linux e PowerShell. Por isso não há
// aspas duplas dentro das simples: o PowerShell as perderia.
func restoreCommands(kind string, sp store.JobSpec, file string) ([]guideCmd, string) {
	name := func(s, missing string) string {
		if source.ValidName(s) {
			return s
		}
		return missing
	}
	c := name(sp.Container, "CONTAINER")
	db := func(restore string) []guideCmd {
		const tmp = "/tmp/restaurar.gz"
		return []guideCmd{{Code: "docker cp " + file + " " + c + ":" + tmp + "\ndocker exec " + c + " sh -c 'gunzip -c " + tmp + " | " + restore + "'\ndocker exec -u 0 " + c + " rm " + tmp}}
	}
	switch kind {
	case store.TypePostgres:
		note := ""
		if sp.DBName == "" {
			note = "PostgreSQL: avisos de que o usuário atual não pode ser removido ou já existe são normais."
		}
		return db("PGPASSWORD=${PGPASSWORD:-$POSTGRES_PASSWORD} psql -q -o /dev/null -U " + name(sp.DBUser, "postgres") + " -d " + name(sp.DBName, "postgres")), note
	case store.TypeMySQL:
		return db("MYSQL_PWD=${MYSQL_ROOT_PASSWORD:-$MARIADB_ROOT_PASSWORD} $(command -v mysql || command -v mariadb) -uroot"), ""
	case store.TypeMongo:
		return db("mongorestore --archive --drop ${MONGO_INITDB_ROOT_USERNAME:+-u $MONGO_INITDB_ROOT_USERNAME -p $MONGO_INITDB_ROOT_PASSWORD --authenticationDatabase admin}"), ""
	}
	vols := sp.Volumes
	if len(vols) == 0 {
		vols = []string{"VOLUME"}
	}
	var out []guideCmd
	for _, v := range vols {
		v = name(v, "VOLUME")
		g := guideCmd{Code: fmt.Sprintf(`docker run --rm -v %s:/destino -v "${PWD}:/origem" alpine tar -xzf /origem/%s -C /destino --strip-components=1 %s`, v, file, v)}
		if len(vols) > 1 {
			g.Label = "Volume " + v
		}
		out = append(out, g)
	}
	return out, "Os donos e as permissões são mantidos. Arquivos que só existem no volume atual continuam lá."
}
