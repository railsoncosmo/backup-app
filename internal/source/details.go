package source

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Details reúne tudo o que o painel mostra de um container. Nunca traz valores
// de variáveis de ambiente, que costumam ter senhas: só os nomes.
type Details struct {
	Container
	ID       string
	Hostname string
	Platform string
	Driver   string // onde o Docker guarda as camadas (overlay2…)
	LogPath  string

	ImageID      string
	ImageSize    int64
	ImageCreated time.Time
	ImageArch    string

	Created, StartedAt, FinishedAt time.Time
	ExitCode, Restarts             int
	OOMKilled                      bool
	StateError                     string
	Health                         string // healthy, unhealthy, starting ou vazio

	Command, WorkingDir, User string
	RestartPolicy             string
	MemoryLimit               int64 // bytes; 0 = sem limite
	CPULimit                  float64
	Privileged                bool

	Service, ComposeDir, ComposeFile string

	Mounts   []Mount
	Ports    []Port
	Networks []Network
	EnvNames []string
}

type Mount struct {
	Type   string // volume, bind ou tmpfs
	Name   string // só volumes
	Source string // caminho na máquina do Docker
	Target string // caminho dentro do container
	RW     bool
}

type Port struct {
	Container string // "5432/tcp"
	Host      string // "0.0.0.0:5435"; vazio = não publicada
}

type Network struct {
	Name, IP, Gateway string
	Aliases           []string
}

// Inspect lê os detalhes de um container.
func (d Docker) Inspect(ctx context.Context, name string) (*Details, error) {
	if !ValidName(name) {
		return nil, fmt.Errorf("nome de container inválido")
	}
	out, err := exec.CommandContext(ctx, d.Bin, "container", "inspect", name).Output()
	if err != nil {
		return nil, fmt.Errorf("docker inspect: %w", cmdErr(err))
	}
	det, err := parseDetails(out)
	if err != nil {
		return nil, err
	}
	// A imagem pode já ter sido apagada: sem ela, só faltam estes campos.
	if out, err := exec.CommandContext(ctx, d.Bin, "image", "inspect", det.ImageID).Output(); err == nil {
		var img []struct {
			Size         int64
			Created      time.Time
			Architecture string
		}
		if json.Unmarshal(out, &img) == nil && len(img) > 0 {
			det.ImageSize, det.ImageCreated, det.ImageArch = img[0].Size, img[0].Created, img[0].Architecture
		}
	}
	return det, nil
}

func parseDetails(data []byte) (*Details, error) {
	base, err := parseInspect(data)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		ID, Image, Path, Platform, Driver, LogPath string
		Args                                       []string
		Created                                    time.Time
		RestartCount                               int
		State                                      struct {
			ExitCode              int
			OOMKilled             bool
			Error                 string
			StartedAt, FinishedAt time.Time
			Health                *struct{ Status string }
		}
		Config struct {
			Hostname, User, WorkingDir string
			Env                        []string
			Labels                     map[string]string
		}
		HostConfig struct {
			Memory, NanoCpus int64
			Privileged       bool
			RestartPolicy    struct{ Name string }
		}
		Mounts []struct {
			Type, Name, Source, Destination string
			RW                              bool
		}
		NetworkSettings struct {
			Ports    map[string][]struct{ HostIP, HostPort string }
			Networks map[string]struct {
				IPAddress, Gateway string
				Aliases            []string
			}
		}
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("lendo docker inspect: %w", err)
	}
	if len(raw) == 0 || len(base) == 0 {
		return nil, fmt.Errorf("container não encontrado")
	}
	r := raw[0]
	d := &Details{Container: base[0], ID: r.ID, Hostname: r.Config.Hostname, Platform: r.Platform, Driver: r.Driver, LogPath: r.LogPath,
		ImageID: r.Image, Created: r.Created, StartedAt: r.State.StartedAt, FinishedAt: r.State.FinishedAt,
		ExitCode: r.State.ExitCode, Restarts: r.RestartCount, OOMKilled: r.State.OOMKilled, StateError: r.State.Error,
		Command: maskSecrets(append([]string{r.Path}, r.Args...)), WorkingDir: r.Config.WorkingDir, User: r.Config.User,
		RestartPolicy: r.HostConfig.RestartPolicy.Name, MemoryLimit: r.HostConfig.Memory,
		CPULimit: float64(r.HostConfig.NanoCpus) / 1e9, Privileged: r.HostConfig.Privileged,
		Service:     r.Config.Labels["com.docker.compose.service"],
		ComposeDir:  r.Config.Labels["com.docker.compose.project.working_dir"],
		ComposeFile: r.Config.Labels["com.docker.compose.project.config_files"]}
	if r.State.Health != nil {
		d.Health = r.State.Health.Status
	}
	for _, m := range r.Mounts {
		d.Mounts = append(d.Mounts, Mount{Type: m.Type, Name: m.Name, Source: m.Source, Target: m.Destination, RW: m.RW})
	}
	sort.Slice(d.Mounts, func(i, j int) bool { return d.Mounts[i].Target < d.Mounts[j].Target })
	for p, binds := range r.NetworkSettings.Ports {
		if len(binds) == 0 {
			d.Ports = append(d.Ports, Port{Container: p})
		}
		for _, b := range binds {
			if b.HostIP == "::" && len(binds) > 1 {
				continue // a mesma porta em IPv6
			}
			d.Ports = append(d.Ports, Port{Container: p, Host: b.HostIP + ":" + b.HostPort})
		}
	}
	sort.Slice(d.Ports, func(i, j int) bool {
		return d.Ports[i].Container+d.Ports[i].Host < d.Ports[j].Container+d.Ports[j].Host
	})
	for n, v := range r.NetworkSettings.Networks {
		d.Networks = append(d.Networks, Network{Name: n, IP: v.IPAddress, Gateway: v.Gateway, Aliases: v.Aliases})
	}
	sort.Slice(d.Networks, func(i, j int) bool { return d.Networks[i].Name < d.Networks[j].Name })
	for _, e := range r.Config.Env {
		name, _, _ := strings.Cut(e, "=")
		d.EnvNames = append(d.EnvNames, name)
	}
	sort.Strings(d.EnvNames)
	return d, nil
}

var (
	reSecretName = regexp.MustCompile(`(?i)pass|pwd|secret|token|key|credential|auth`)
	reSecretPair = regexp.MustCompile(`(?i)([\w.-]*(?:pass|pwd|secret|token|key|credential|auth)[\w.-]*\s*[=:]\s*)("[^"]*"|'[^']*'|[^\s"']+)`)
	reSecretFlag = regexp.MustCompile(`(?i)(--?[\w-]*(?:pass|pwd|secret|token|key|credential|auth)[\w-]*\s+)("[^"]*"|'[^']*'|[^\s"'-][^\s"']*)`)
	reURLSecret  = regexp.MustCompile(`(://[^/\s:@]*:)[^@\s]+@`)
)

const mask = "••••"

// maskSecrets junta o comando escondendo senhas passadas como argumento
// ("--requirepass x", "--password=x", "postgres://u:x@host").
func maskSecrets(args []string) string {
	out := make([]string, len(args))
	hide := false
	for i, a := range args {
		switch {
		case hide && !strings.HasPrefix(a, "-"):
			out[i] = mask
		default:
			a = reURLSecret.ReplaceAllString(a, "${1}"+mask+"@")
			a = reSecretPair.ReplaceAllString(a, "${1}"+mask)
			out[i] = reSecretFlag.ReplaceAllString(a, "${1}"+mask)
		}
		hide = strings.HasPrefix(args[i], "-") && !strings.ContainsAny(args[i], "= ") && reSecretName.MatchString(args[i])
	}
	return strings.Join(out, " ")
}

// Usage são os números que o Docker demora a calcular (segundos).
type Usage struct {
	CPU     string            `json:"cpu"`
	Memory  string            `json:"memory"`
	Network string            `json:"network"`
	Disk    string            `json:"disk"`
	PIDs    string            `json:"pids"`
	Written int64             `json:"-"` // gravado pelo container fora dos volumes; -1 = desconhecido
	Total   int64             `json:"-"` // imagem + gravado
	Volumes map[string]string `json:"volumes"`
}

var reUnit = regexp.MustCompile(`(\d)([kMGTP]?i?B)`)

// spaced: "81.41MiB" → "81.41 MiB".
func spaced(s string) string { return reUnit.ReplaceAllString(s, "$1 $2") }

// Usage mede consumo e tamanhos em paralelo. O que falhar fica vazio.
func (d Docker) Usage(ctx context.Context, name string) (*Usage, error) {
	if !ValidName(name) {
		return nil, fmt.Errorf("nome de container inválido")
	}
	u := &Usage{Written: -1, Total: -1, Volumes: map[string]string{}}
	var wg sync.WaitGroup
	run := func(use func([]byte), args ...string) {
		wg.Go(func() {
			if out, err := exec.CommandContext(ctx, d.Bin, args...).Output(); err == nil {
				use(bytes.TrimSpace(out))
			}
		})
	}
	run(func(b []byte) {
		var s struct{ CPUPerc, MemUsage, NetIO, BlockIO, PIDs string }
		if json.Unmarshal(b, &s) == nil && s.PIDs != "0" { // parado: tudo zero
			u.CPU, u.Memory, u.Network, u.Disk, u.PIDs = s.CPUPerc, spaced(s.MemUsage), spaced(s.NetIO), spaced(s.BlockIO), s.PIDs
		}
	}, "stats", "--no-stream", "--format", "{{json .}}", name)
	run(func(b []byte) {
		if w, t, ok := strings.Cut(string(b), " "); ok {
			if n, err := strconv.ParseInt(w, 10, 64); err == nil {
				u.Written = n
			}
			if n, err := strconv.ParseInt(t, 10, 64); err == nil {
				u.Total = n
			}
		}
	}, "container", "inspect", "--size", "--format", "{{.SizeRw}} {{.SizeRootFs}}", name)
	run(func(b []byte) {
		var s struct{ Volumes []struct{ Name, Size string } }
		if json.Unmarshal(b, &s) == nil {
			for _, v := range s.Volumes {
				u.Volumes[v.Name] = spaced(v.Size)
			}
		}
	}, "system", "df", "-v", "--format", "{{json .}}")
	wg.Wait()
	return u, nil
}
