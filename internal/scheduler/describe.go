package scheduler

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Os padrões abaixo são os mesmos que o formulário (app.js) monta. Qualquer
// outra expressão é mostrada como cron "personalizado".
var (
	reDaily   = regexp.MustCompile(`^(\d{1,2}) (\d{1,2}) \* \* \*$`)
	reWeekly  = regexp.MustCompile(`^(\d{1,2}) (\d{1,2}) \* \* ([0-6](?:,[0-6])*)$`)
	reHours   = regexp.MustCompile(`^0 \*(?:/(\d{1,2}))? \* \* \*$`)
	reMonthly = regexp.MustCompile(`^(\d{1,2}) (\d{1,2}) (\d{1,2}) \* \*$`)
)

var weekdayNames = []string{"domingo", "segunda", "terça", "quarta", "quinta", "sexta", "sábado"}

// Describe traduz uma expressão cron para português ("Todo dia às 02:00").
func Describe(expr string) string {
	expr = strings.Join(strings.Fields(expr), " ")
	if err := Validate(expr); err != nil {
		return ""
	}
	if m := reDaily.FindStringSubmatch(expr); m != nil {
		return "Todo dia às " + hhmm(m[2], m[1])
	}
	if m := reWeekly.FindStringSubmatch(expr); m != nil {
		return weekdays(m[3]) + " às " + hhmm(m[2], m[1])
	}
	if m := reHours.FindStringSubmatch(expr); m != nil {
		if m[1] == "" || m[1] == "1" {
			return "De hora em hora"
		}
		return "A cada " + m[1] + " horas"
	}
	if m := reMonthly.FindStringSubmatch(expr); m != nil {
		return "Todo dia " + strings.TrimLeft(m[3], "0") + " do mês às " + hhmm(m[2], m[1])
	}
	return "Personalizado (cron: " + expr + ")"
}

func hhmm(h, m string) string {
	hi, _ := strconv.Atoi(h)
	mi, _ := strconv.Atoi(m)
	return fmt.Sprintf("%02d:%02d", hi, mi)
}

func weekdays(list string) string {
	seen := map[int]bool{}
	for _, p := range strings.Split(list, ",") {
		d, _ := strconv.Atoi(p)
		seen[d] = true
	}
	switch {
	case len(seen) == 7:
		return "Todo dia"
	case len(seen) == 5 && !seen[0] && !seen[6]:
		return "De segunda a sexta"
	case len(seen) == 2 && seen[0] && seen[6]:
		return "Sábado e domingo"
	}
	var names []string
	for _, d := range []int{1, 2, 3, 4, 5, 6, 0} { // semana começando na segunda
		if seen[d] {
			names = append(names, weekdayNames[d])
		}
	}
	if len(names) == 1 {
		if names[0] == "sábado" || names[0] == "domingo" {
			return "Todo " + names[0]
		}
		return "Toda " + names[0]
	}
	return "Toda " + strings.Join(names[:len(names)-1], ", ") + " e " + names[len(names)-1]
}
