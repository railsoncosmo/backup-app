package scheduler

import "testing"

func TestDescribe(t *testing.T) {
	cases := map[string]string{
		"0 2 * * *":         "Todo dia às 02:00",
		"30 14 * * *":       "Todo dia às 14:30",
		"0 3 * * 1,2,3,4,5": "De segunda a sexta às 03:00",
		"0 3 * * 0,6":       "Sábado e domingo às 03:00",
		"15 1 * * 1,3,5":    "Toda segunda, quarta e sexta às 01:15",
		"0 4 * * 0":         "Todo domingo às 04:00",
		"0 * * * *":         "De hora em hora",
		"0 */6 * * *":       "A cada 6 horas",
		"0 5 1 * *":         "Todo dia 1 do mês às 05:00",
		"*/10 * * * *":      "Personalizado (cron: */10 * * * *)",
		"isso não é cron":   "",
	}
	for expr, want := range cases {
		if got := Describe(expr); got != want {
			t.Errorf("Describe(%q) = %q, quero %q", expr, got, want)
		}
	}
}
