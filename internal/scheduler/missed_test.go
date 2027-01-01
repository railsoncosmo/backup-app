package scheduler

import (
	"testing"
	"time"
)

func TestMissed(t *testing.T) {
	s := New(time.UTC, nil, nil)
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, time.UTC) }
	for _, c := range []struct {
		name, expr       string
		since, now, want time.Time
	}{
		{"rodou no último horário", "0 18 * * *", at(21, 18, 0), at(22, 9, 0), time.Time{}},
		{"pulou ontem", "0 18 * * *", at(20, 18, 1), at(22, 9, 0), at(21, 18, 0)},
		{"acabou de dar a hora", "0 18 * * *", at(21, 18, 0), at(22, 18, 1), time.Time{}},
		{"passou da tolerância", "0 18 * * *", at(21, 18, 0), at(22, 18, 5), at(22, 18, 0)},
		{"parado há semanas, cron frequente", "*/5 * * * *", at(1, 0, 0), at(22, 9, 0), at(22, 8, 55)},
		{"mensal", "0 3 1 * *", at(1, 2, 0), at(22, 9, 0), at(1, 3, 0)},
		{"inválida", "x", at(1, 0, 0), at(22, 9, 0), time.Time{}},
	} {
		if got := s.Missed(c.expr, c.since, c.now); !got.Equal(c.want) {
			t.Errorf("%s: %v, quero %v", c.name, got, c.want)
		}
	}
}
