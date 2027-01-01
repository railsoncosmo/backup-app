package web

import (
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/store"
)

// Histórico: todas as execuções, por dia, com filtros na URL (dá para salvar
// ou compartilhar o endereço, e a atualização ao vivo respeita o filtro).

const historyPage = 50

type historyRun struct {
	store.Run
	Problem *problem
}

type historyDay struct {
	Label string
	Runs  []historyRun
}

type statusTab struct {
	Label, Status, URL string
	Count              int
}

type runsData struct {
	Jobs   []store.Job
	Job    string // id, ou vazio
	Period string // dias, ou vazio
	Status string

	Tabs         []statusTab
	Days         []historyDay
	Total        int // com os filtros atuais
	From, To     int
	Newer, Older string // endereços das páginas vizinhas
}

func (d runsData) Filtered() bool { return d.Job != "" || d.Period != "" || d.Status != "" }

func (d runsData) url(status string, page int) string {
	q := url.Values{}
	for k, v := range map[string]string{"job": d.Job, "dias": d.Period, "status": status} {
		if v != "" {
			q.Set(k, v)
		}
	}
	if page > 1 {
		q.Set("pagina", strconv.Itoa(page))
	}
	if len(q) == 0 {
		return "/runs"
	}
	return "/runs?" + q.Encode()
}

func (s *Server) runsPage(w http.ResponseWriter, r *http.Request) {
	ctx, q := r.Context(), r.URL.Query()
	now := time.Now().In(s.Cfg.Location)
	var d runsData
	var f store.RunFilter

	if id, _ := strconv.ParseInt(q.Get("job"), 10, 64); id > 0 {
		d.Job, f.JobID = strconv.FormatInt(id, 10), id
	}
	if n, _ := strconv.Atoi(q.Get("dias")); n == 1 || n == 7 || n == 30 || n == 90 {
		d.Period = strconv.Itoa(n)
		f.Since = time.Date(now.Year(), now.Month(), now.Day()-n+1, 0, 0, 0, 0, s.Cfg.Location) // 1 = só hoje
	}
	counts, err := s.Store.CountRuns(ctx, f)
	if err != nil {
		s.fail(w, err)
		return
	}
	all := 0
	for _, n := range counts {
		all += n
	}
	d.Total = all
	d.Tabs = []statusTab{{"Todas", "", d.url("", 1), all}}
	for _, t := range []statusTab{{Label: "Sucesso", Status: store.StatusSuccess}, {Label: "Falha", Status: store.StatusFailed}, {Label: "Interrompidas", Status: store.StatusInterrupted}} {
		t.Count, t.URL = counts[t.Status], d.url(t.Status, 1)
		d.Tabs = append(d.Tabs, t)
		if q.Get("status") == t.Status {
			d.Status, f.Status, d.Total = t.Status, t.Status, t.Count
		}
	}

	num, _ := strconv.Atoi(q.Get("pagina"))
	num = max(1, min(num, (d.Total+historyPage-1)/historyPage))
	offset := (num - 1) * historyPage
	runs, err := s.Store.FindRuns(ctx, f, historyPage, offset)
	if err != nil {
		s.fail(w, err)
		return
	}
	d.From, d.To = offset+1, offset+len(runs)
	if num > 1 {
		d.Newer = d.url(d.Status, num-1)
	}
	if d.To < d.Total {
		d.Older = d.url(d.Status, num+1)
	}

	d.Jobs, _ = s.Store.ListJobs(ctx)
	jobs := map[int64]store.Job{}
	for _, j := range d.Jobs {
		jobs[j.ID] = j
	}
	refresh := 0
	for _, run := range runs {
		hr := historyRun{Run: run}
		if run.Active() {
			refresh = 5
		} else if run.Status == store.StatusFailed {
			hr.Problem = explain(run.Error, jobs[run.JobID.Int64])
		}
		label := dayLabel(run.StartedAt.In(s.Cfg.Location), now)
		if n := len(d.Days); n == 0 || d.Days[n-1].Label != label {
			d.Days = append(d.Days, historyDay{Label: label})
		}
		day := &d.Days[len(d.Days)-1]
		day.Runs = append(day.Runs, hr)
	}
	s.render(w, r, "runs", page{Title: "Histórico", Refresh: refresh, Data: d})
}

// dayLabel: "Hoje, 22/12", "Ontem, 21/12", "dom 20/12", "sex 20/12/2025".
func dayLabel(t, now time.Time) string {
	same := func(o time.Time) bool { return t.Year() == o.Year() && t.YearDay() == o.YearDay() }
	switch {
	case same(now):
		return "Hoje, " + t.Format("02/01")
	case same(now.AddDate(0, 0, 1)):
		return "Amanhã, " + t.Format("02/01")
	case same(now.AddDate(0, 0, -1)):
		return "Ontem, " + t.Format("02/01")
	case t.Year() != now.Year():
		return localizeWeekdays([]string{t.Format("Mon 02/01/2006")})[0]
	}
	return localizeWeekdays([]string{t.Format("Mon 02/01")})[0]
}
