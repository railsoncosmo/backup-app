package web

import (
	"strings"
	"testing"

	"github.com/railsoncosmo/hub-backup/internal/source"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

func TestGroupContainers(t *testing.T) {
	row := func(name, project string, on bool) containerRow {
		return containerRow{Container: source.Container{Name: name, Project: project, Running: on}}
	}
	var got []string
	for _, g := range groupContainers([]containerRow{row("a", "zeta", true), row("b", "", true), row("c", "beta", true),
		row("d", "alfa", false), row("e", "zeta", false)}) {
		got = append(got, g.Name+": "+g.Summary())
	}
	if s := strings.Join(got, " | "); s != "beta: 1 ligado | zeta: 1 ligado, 1 parado | alfa: 1 parado | : 1 ligado" {
		t.Fatal(s)
	}
}

func TestContainerRow(t *testing.T) {
	c := containerRow{Container: source.Container{Kind: store.TypeVolume, Volumes: []string{strings.Repeat("ab12", 16), "dados"}}}
	if s := strings.Join(c.VolumeNames(), ","); s != "sem nome (ab12ab12),dados" {
		t.Error(s)
	}
	if c.Tags() != "nobackup" {
		t.Error(c.Tags())
	}
	if empty := (containerRow{Container: source.Container{Kind: store.TypeVolume}}); empty.HasData() || empty.Tags() != "" {
		t.Error("container sem volume não tem o que copiar")
	}
}
