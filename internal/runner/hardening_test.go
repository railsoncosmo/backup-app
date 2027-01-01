package runner

import (
	"bytes"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/store"
	"github.com/railsoncosmo/hub-backup/internal/vault"
)

func TestEncolheu(t *testing.T) {
	const ext, novo = ".sql.gz", "2026-12-24_1800.sql.gz"
	files := []vault.File{{Name: "2026-11-01_1800.sql.gz", Size: 9000}, {Name: "2026-12-10_1800.sql.gz", Size: 1000}, {Name: "2026-12-23_1800.sql.gz", Size: 10},
		{Name: "2026-12-20_1800.tar.gz", Size: 9000}, {Name: "2030-01-01_0000.sql.gz", Size: 9000}}
	for size, want := range map[int64]int64{10: 1000, 499: 1000, 500: 0, 5000: 0} {
		if got := shrunk(files, ext, novo, size, 7, time.UTC); got != want {
			t.Errorf("%d: %d, quero %d", size, got, want)
		}
	}
}

// Backups inúteis não fazem a limpeza apagar os bons.
func TestBackupPequenoSeguraALimpeza(t *testing.T) {
	e := setup(t)
	now := time.Now().UTC()
	vencido := "backups/vps-01/pg/" + now.AddDate(0, 0, -10).Format(stampMinute) + ".sql.gz"
	e.Put(t, vencido, strings.Repeat("x", 100_000))
	run, _ := e.run(t, dbJob())
	if run.Status != store.StatusSuccess || !strings.Contains(run.Warning(), "bem menor") || !run.Stored() {
		t.Errorf("%+v", run)
	}
	if got := e.Files("backups/vps-01/pg"); len(got) != 2 {
		t.Errorf("na conta: %v", got)
	}
}

func TestWebhookForaDoLog(t *testing.T) {
	var out bytes.Buffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	(&Runner{WebhookURL: "http://127.0.0.1:1/segredo"}).notify("x", 1, "y")
	if s := out.String(); strings.Contains(s, "segredo") || !strings.Contains(s, "webhook:") {
		t.Error(s)
	}
}
