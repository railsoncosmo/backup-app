package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/runner"
	"github.com/railsoncosmo/hub-backup/internal/source"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

type containerRow struct {
	source.Container
	Jobs []store.Job // jobs que já fazem backup deste container
}

// HasData diz se há algo que um job consiga copiar (dump ou volume).
func (c containerRow) HasData() bool { return c.Kind != store.TypeVolume || len(c.Volumes) > 0 }

// VolumeNames troca o código dos volumes sem nome (64 caracteres) por algo legível.
func (c containerRow) VolumeNames() []string {
	out := make([]string, len(c.Volumes))
	for i, v := range c.Volumes {
		out[i] = v
		if len(v) == 64 && strings.Trim(v, "0123456789abcdef") == "" {
			out[i] = "sem nome (" + v[:8] + ")"
		}
	}
	return out
}

// Tags alimenta os filtros da página (ver app.js).
func (c containerRow) Tags() string {
	var t []string
	if c.Running {
		t = append(t, "on")
	}
	if c.Kind != store.TypeVolume {
		t = append(t, "db")
	}
	if len(c.Jobs) == 0 && c.HasData() {
		t = append(t, "nobackup")
	}
	return strings.Join(t, " ")
}

// containerGroup reúne os containers de um mesmo projeto (Compose, Swarm ou kind).
type containerGroup struct {
	Name    string // vazio = sem projeto
	Rows    []containerRow
	Running int
}

// Summary: "3 ligados", "2 ligados, 1 parado"…
func (g containerGroup) Summary() string {
	n := func(n int, s string) string {
		if n != 1 {
			s += "s"
		}
		return fmt.Sprintf("%d %s", n, s)
	}
	off := len(g.Rows) - g.Running
	switch {
	case off == 0:
		return n(g.Running, "ligado")
	case g.Running == 0:
		return n(off, "parado")
	}
	return n(g.Running, "ligado") + ", " + n(off, "parado")
}

type containersData struct {
	Server   string
	Servers  []guideTab // vazio = só existe a máquina do painel
	Groups   []containerGroup
	Total    int
	WithData int // quantos têm algo para copiar
	Covered  int // destes, quantos têm pelo menos um job
	Err      string
}

// groupContainers agrupa por projeto: primeiro os que têm algo ligado, depois
// por nome; os avulsos ficam no fim. Dentro do grupo vale a ordem recebida.
func groupContainers(rows []containerRow) []containerGroup {
	var out []containerGroup
	at := map[string]int{}
	for _, r := range rows {
		i, ok := at[r.Project]
		if !ok {
			i = len(out)
			at[r.Project] = i
			out = append(out, containerGroup{Name: r.Project})
		}
		out[i].Rows = append(out[i].Rows, r)
		if r.Running {
			out[i].Running++
		}
	}
	slices.SortStableFunc(out, func(a, b containerGroup) int {
		rank := func(g containerGroup) int {
			switch {
			case g.Name == "":
				return 2
			case g.Running == 0:
				return 1
			}
			return 0
		}
		if d := rank(a) - rank(b); d != 0 {
			return d
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

func (s *Server) containersPage(w http.ResponseWriter, r *http.Request) {
	var d containersData
	var err error
	if d.Server, d.Servers, err = s.pickServer(r, "/containers"); err != nil {
		s.fail(w, err)
		return
	}
	cs, err := s.listContainers(r.Context(), d.Server)
	if err != nil {
		d.Err = err.Error()
	}
	jobs, _ := s.Store.ListJobs(r.Context())
	rows := make([]containerRow, 0, len(cs))
	for _, c := range cs {
		row := containerRow{Container: c, Jobs: jobsFor(d.Server, c, jobs)}
		if row.HasData() {
			d.WithData++
			if len(row.Jobs) > 0 {
				d.Covered++
			}
		}
		rows = append(rows, row)
	}
	d.Total, d.Groups = len(rows), groupContainers(rows)
	s.render(w, r, "containers", page{Title: "Containers", Data: d})
}

// jobsFor devolve os jobs que cobrem o container: dump dele, parada dele ou cópia de um volume dele.
func jobsFor(server string, c source.Container, jobs []store.Job) []store.Job {
	var out []store.Job
	for _, j := range jobs {
		if j.Server != server {
			continue
		}
		hit := j.Spec.Container == c.Name || slices.Contains(j.Spec.StopContainers, c.Name)
		for _, v := range c.Volumes {
			hit = hit || slices.Contains(j.Spec.Volumes, v)
		}
		if hit {
			out = append(out, j)
		}
	}
	return out
}

type containerDetail struct {
	source.Details
	Server string
	Jobs   []store.Job
}

func (c containerDetail) HasData() bool { return containerRow{Container: c.Container}.HasData() }

// Volume devolve o nome legível de um volume (ver VolumeNames).
func (containerDetail) Volume(name string) string {
	return containerRow{Container: source.Container{Volumes: []string{name}}}.VolumeNames()[0]
}

// containerPage mostra tudo de um container. O app.js abre o mesmo conteúdo
// num modal; sem JS, o botão leva a esta página.
func (s *Server) containerPage(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	server := r.URL.Query().Get("servidor")
	d, err := s.machine(server).Inspect(ctx, r.PathValue("name"))
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		s.render(w, r, "container", page{Title: "Container", Error: "Não foi possível ler este container: " + err.Error()})
		return
	}
	jobs, _ := s.Store.ListJobs(ctx)
	s.render(w, r, "container", page{Title: d.Name, Data: containerDetail{Details: *d, Server: server, Jobs: jobsFor(server, d.Container, jobs)}})
}

// containerUsage devolve consumo e tamanhos, que o Docker leva segundos para calcular.
func (s *Server) containerUsage(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	u, err := s.machine(r.URL.Query().Get("servidor")).Usage(ctx, r.PathValue("name"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	size := func(n int64) string {
		if n < 0 {
			return ""
		}
		return runner.HumanBytes(n)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(struct {
		*source.Usage
		Written string `json:"written"`
		Total   string `json:"total"`
	}{u, size(u.Written), size(u.Total)})
}
