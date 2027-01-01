package web

import (
	"testing"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/runner"
)

func TestActiveRun(t *testing.T) {
	const mb = 1 << 20
	for name, c := range map[string]struct {
		a             activeRun
		pct           int
		amount, speed string
	}{
		"volume":          {activeRun{copying: true, Total: 100 * mb, Live: runner.Live{Done: 68 * mb, Rate: 4 * mb}}, 68, "68.0 MiB de 100.0 MiB", "4.0 MiB/s, faltam 9 s"},
		"banco estimado":  {activeRun{copying: true, Total: 100 * mb, Estimated: true, Live: runner.Live{Done: 50 * mb}}, 50, "50.0 MiB de cerca de 100.0 MiB", ""},
		"banco cresceu":   {activeRun{copying: true, Total: 100 * mb, Estimated: true, Live: runner.Live{Done: 130 * mb, Rate: mb}}, 99, "130.0 MiB de cerca de 100.0 MiB", "1.0 MiB/s"},
		"primeiro backup": {activeRun{copying: true, Live: runner.Live{Done: 5 * mb}}, 0, "5.0 MiB copiados", ""},
		"começando":       {activeRun{copying: true, Total: 9}, 0, "Preparando…", ""},
		"outra etapa":     {activeRun{Total: 100, Live: runner.Live{Done: 100, Rate: 5}}, 0, "", ""},
	} {
		if c.a.Percent() != c.pct || c.a.Amount() != c.amount || c.a.Speed() != c.speed {
			t.Errorf("%s: %d %q %q", name, c.a.Percent(), c.a.Amount(), c.a.Speed())
		}
	}
	if s := shortLeft(66 * time.Minute); s != "1 h 6 min" {
		t.Error(s)
	}
}
