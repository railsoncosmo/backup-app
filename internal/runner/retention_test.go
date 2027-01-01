package runner

import (
	"reflect"
	"testing"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/vault"
)

func TestVencidos(t *testing.T) {
	const ext, novo = ".sql.gz", "2026-12-24_1800.sql.gz"
	now := time.Date(2026, 12, 24, 18, 5, 0, 0, time.UTC)
	files := []vault.File{{Name: "2026-12-17_1800.sql.gz"}, {Name: "2026-12-17_1801.sql.gz"}, {Name: "2026-12-10_180000.sql.gz"},
		{Name: "2026-12-10_1800.sql.gz.enviando"}, {Name: "2026-12-10_1800.tar.gz"}, {Name: "x-2026-12-10_1800.sql.gz"}, {Name: "2030-01-01_0000.sql.gz"}, {Name: novo}}
	if got := expired(files, ext, novo, 7, now, time.UTC); !reflect.DeepEqual(got, []string{"2026-12-17_1800.sql.gz", "2026-12-10_180000.sql.gz"}) {
		t.Errorf("%v", got)
	}
	if got := expired(files, ext, "2030-01-01_0000.sql.gz", 7, now, time.UTC); got != nil {
		t.Errorf("data no futuro removeu %v", got)
	}
	if n := newName(now, ext, files); n != "2026-12-24_1805.sql.gz" {
		t.Error(n)
	}
	if n := newName(now.Add(-5*time.Minute), ext, files); n != "2026-12-24_180000.sql.gz" {
		t.Error(n)
	}
}
