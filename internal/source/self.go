package source

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
)

var reContainerID = regexp.MustCompile(`/containers/([0-9a-f]{64})/`)

// selfID é o container onde o próprio painel roda; "" fora de um container.
var selfID = sync.OnceValue(func() string {
	if _, err := os.Stat("/.dockerenv"); err != nil {
		return ""
	}
	b, _ := os.ReadFile("/proc/self/mountinfo") // o Docker monta /etc/hostname a partir da pasta do container
	if m := reContainerID.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	h, _ := os.Hostname() // o começo do ID, se ninguém trocou
	return h
})

// SelfName é o nome do container do painel, ou "".
func (d Docker) SelfName(ctx context.Context) string {
	id := selfID()
	if !ValidName(id) {
		return ""
	}
	out, err := exec.CommandContext(ctx, d.Bin, "inspect", "--type", "container", "--format", "{{.Name}}", id).Output()
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(string(out)), "/")
}

// IsSelf diz se name é o container do painel: pará-lo interromperia o próprio backup,
// e não sobraria ninguém para religá-lo.
func (d Docker) IsSelf(ctx context.Context, name string) bool {
	id := selfID()
	if id == "" || !ValidName(name) {
		return false
	}
	out, err := exec.CommandContext(ctx, d.Bin, "inspect", "--type", "container", "--format", "{{.Id}}", name).Output()
	return err == nil && strings.HasPrefix(strings.TrimSpace(string(out)), id)
}

// MachineName é o nome da máquina onde o Docker roda.
func (d Docker) MachineName(ctx context.Context) string {
	out, err := exec.CommandContext(ctx, d.Bin, "info", "--format", "{{.Name}}").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
