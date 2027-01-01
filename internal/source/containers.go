package source

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"sort"
	"strings"

	"github.com/railsoncosmo/hub-backup/internal/store"
)

// Container é o que o painel precisa saber de um container para sugerir um job.
type Container struct {
	Name  string `json:"name"`
	Image string `json:"image"`
	// Project agrupa containers relacionados: projeto do Compose, stack do Swarm ou cluster do kind.
	Project string `json:"project"`
	// ImageShort é a imagem para exibição: sem o digest (@sha256:…) e sem o registry.
	ImageShort string   `json:"image_short"`
	State      string   `json:"state"` // running, exited, paused…
	Running    bool     `json:"running"`
	Kind       string   `json:"kind"`    // tipo de job sugerido: store.TypeVolume, TypePostgres, TypeMySQL ou TypeMongo
	Volumes    []string `json:"volumes"` // volumes nomeados montados (o que um job de volume consegue copiar)
	Binds      []string `json:"binds"`   // pastas do host montadas (bind mounts): não entram no backup de volumes
	DBUser     string   `json:"db_user"` // postgres: POSTGRES_USER, se definido na imagem
}

// ListContainers lista todos os containers (ligados primeiro) com o tipo de job sugerido.
func (d Docker) ListContainers(ctx context.Context) ([]Container, error) {
	ids, err := exec.CommandContext(ctx, d.Bin, "ps", "-a", "-q", "--no-trunc").Output()
	if err != nil {
		return nil, fmt.Errorf("docker ps: %w", cmdErr(err))
	}
	args := append([]string{"inspect"}, strings.Fields(string(ids))...)
	if len(args) == 1 {
		return nil, nil
	}
	out, err := exec.CommandContext(ctx, d.Bin, args...).Output()
	if err != nil {
		// Um container que sumiu entre o ps e o inspect (ex.: um --rm que terminou)
		// faz o inspect sair com erro, mas os demais vêm na saída: usa o que veio.
		if cs, perr := parseInspect(out); perr == nil && len(cs) > 0 {
			return cs, nil
		}
		return nil, fmt.Errorf("docker inspect: %w", cmdErr(err))
	}
	return parseInspect(out)
}

// parseInspect lê a saída de `docker inspect`. Das variáveis de ambiente só
// POSTGRES_USER é lida: senhas nunca saem daqui.
func parseInspect(data []byte) ([]Container, error) {
	var raw []struct {
		Name  string
		State struct {
			Status  string
			Running bool
		}
		Config struct {
			Image  string
			Env    []string
			Labels map[string]string
		}
		Mounts []struct {
			Type   string
			Name   string
			Source string
		}
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("lendo docker inspect: %w", err)
	}
	out := make([]Container, 0, len(raw))
	for _, r := range raw {
		c := Container{
			Name:       strings.TrimPrefix(r.Name, "/"),
			Image:      r.Config.Image,
			ImageShort: ShortImage(r.Config.Image),
			State:      r.State.Status,
			Running:    r.State.Running,
			Kind:       DetectKind(r.Config.Image),
		}
		for _, l := range []string{"com.docker.compose.project", "com.docker.stack.namespace", "io.x-k8s.kind.cluster"} {
			if c.Project == "" {
				c.Project = r.Config.Labels[l]
			}
		}
		for _, m := range r.Mounts {
			switch m.Type {
			case "volume":
				if ValidName(m.Name) {
					c.Volumes = append(c.Volumes, m.Name)
				}
			case "bind":
				c.Binds = append(c.Binds, m.Source)
			}
		}
		if c.Kind == store.TypePostgres {
			for _, e := range r.Config.Env {
				if v, ok := strings.CutPrefix(e, "POSTGRES_USER="); ok && ValidName(v) {
					c.DBUser = v
				}
			}
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Running != out[j].Running {
			return out[i].Running
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// ShortImage encurta a imagem para exibição:
// "quay.io/coreos/etcd:v3.5.17" → "coreos/etcd:v3.5.17", "kindest/node:v1@sha256:ab…" → "kindest/node:v1".
func ShortImage(image string) string {
	if i := strings.Index(image, "@"); i >= 0 {
		image = image[:i]
	}
	if first, rest, ok := strings.Cut(image, "/"); ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		image = rest
	}
	return image
}

// DetectKind sugere o tipo de job pela imagem (ex.: "postgres:17", "bitnami/mariadb", "mongo").
func DetectKind(image string) string {
	name := strings.ToLower(image)
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	if i := strings.IndexAny(name, ":@"); i >= 0 {
		name = name[:i]
	}
	switch {
	case strings.Contains(name, "postgres"), strings.Contains(name, "postgis"), strings.Contains(name, "timescale"):
		return store.TypePostgres
	case strings.Contains(name, "mysql"), strings.Contains(name, "mariadb"), strings.Contains(name, "percona"):
		return store.TypeMySQL
	case strings.Contains(name, "mongo"):
		return store.TypeMongo
	}
	return store.TypeVolume
}

func cmdErr(err error) error {
	if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
		return fmt.Errorf("%w: %s", err, bytes.TrimSpace(ee.Stderr))
	}
	return err
}
