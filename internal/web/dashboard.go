package web

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/runner"
	"github.com/railsoncosmo/hub-backup/internal/source"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

// O painel responde, nesta ordem: os backups estão rodando de fato? quando
// rodam os próximos? o que já foi feito? O log fica na página de cada execução.

type jobRow struct {
	Job       store.Job
	Last      *store.Run
	LastOK    *store.Run // o backup que dá para restaurar
	Next      time.Time
	Missed    time.Time // horário agendado que passou sem nenhuma execução
	Running   bool
	DestName  string
	DestKind  string // Google Drive, AWS S3…
	DestReady bool
	Offline   bool          // o servidor dele não está conectado
	Problem   *problem      // por que a última execução falhou
	Typical   time.Duration // duração mediana dos que deram certo
}

func (j jobRow) Failed() bool {
	return !j.Running && j.Last != nil && j.Last.Status != store.StatusSuccess && !j.Cancelled()
}

func (j jobRow) Cancelled() bool { return !j.Running && j.Last != nil && runner.WasCancelled(*j.Last) }

// Tone resume a situação do job numa cor: ok, warn, bad, busy ou off.
func (j jobRow) Tone() string {
	switch {
	case j.Running:
		return "busy"
	case j.Failed(), j.DestName == "":
		return "bad"
	case !j.Missed.IsZero(), !j.DestReady, j.Offline, j.Cancelled(), j.Last == nil && j.Job.Enabled:
		return "warn"
	case !j.Job.Enabled:
		return "off"
	}
	return "ok"
}

// Status é a situação numa palavra; a cor dela vem de Tone.
func (j jobRow) Status() string {
	switch {
	case j.Running && j.Last != nil && j.Last.Status == store.StatusQueued:
		return "Na fila"
	case j.Running:
		return "Executando"
	case j.Failed():
		return "Falha"
	case j.DestName == "":
		return "Erro"
	case j.Offline:
		return "Fora do ar"
	case !j.Missed.IsZero():
		return "Não executado"
	case j.Cancelled():
		return "Cancelado"
	case !j.DestReady, j.Last == nil && j.Job.Enabled:
		return "Pendente"
	case !j.Job.Enabled:
		return "Pausado"
	}
	return "Executado"
}

// Note explica o que há de errado com o job e como resolver; nil se está tudo certo
// ou se a situação já diz tudo, como em "Não executado".
func (j jobRow) Note() *problem {
	switch {
	case j.Running:
		return nil
	case j.DestName == "":
		return &problem{Title: "O job está sem conexão", Detail: "Escolha para onde enviar o backup.",
			Action: "Editar job", URL: fmt.Sprintf("/jobs/%d/edit", j.Job.ID)}
	case j.Failed() && j.Problem != nil:
		return j.Problem
	case j.Failed():
		return &problem{Title: "Parou antes de terminar", Detail: "O app ou o computador provavelmente foi desligado durante o backup."}
	case j.Offline:
		return &problem{Title: offlineMsg(j.Job.Server), Detail: "Os backups dele falham até a conexão voltar.",
			Action: "Ver servidor", URL: "/servers/" + j.Job.Server}
	case !j.DestReady:
		return &problem{Title: "A conexão " + j.DestName + " não está ligada ao Google", Detail: "Sem isso, o próximo backup vai falhar.",
			Action: "Conectar com Google", URL: fmt.Sprintf("/connections/%d/edit", j.Job.DestinationID)}
	}
	return nil
}

// Blocked diz por que o próximo backup vai falhar com certeza, se for o caso.
func (j jobRow) Blocked() string {
	switch {
	case j.DestName == "":
		return "Vai falhar: o job está sem conexão"
	case !j.DestReady:
		return "Vai falhar: falta conectar com o Google"
	case j.Offline:
		return "Vai falhar se o servidor " + j.Job.Server + " não voltar"
	}
	return ""
}

// Alert é a situação só quando ela pede atenção; vazio se está tudo certo. A aba
// Backups mostra a configuração, e o andamento normal fica no Painel e no Histórico.
func (j jobRow) Alert() string {
	if j.Running || j.Failed() || j.DestName == "" || !j.DestReady || !j.Missed.IsZero() {
		return j.Status()
	}
	return ""
}

// Source diz de onde saem os dados: o container do banco ou os volumes.
func (j jobRow) Source() string {
	if j.Job.Server != "" {
		return j.origin() + ", em " + j.Job.Server
	}
	return j.origin()
}

func (j jobRow) origin() string {
	if j.Job.Type != store.TypeVolume {
		return "container " + j.Job.Spec.Container
	}
	if v := j.Job.Spec.Volumes; len(v) > 1 {
		return fmt.Sprintf("%s e mais %d", v[0], len(v)-1)
	}
	return strings.Join(j.Job.Spec.Volumes, "")
}

// doneRun é uma execução com o tipo do job (vazio se ele já foi excluído).
type doneRun struct {
	store.Run
	Type string
}

type upcoming struct {
	At  time.Time
	Row jobRow
}

// agendaDay junta os agendamentos de um mesmo dia.
type agendaDay struct {
	Label string
	Items []upcoming
}

// agenda separa o próximo agendamento e agrupa os seguintes por dia.
func agenda(list []upcoming, now time.Time, loc *time.Location) (*upcoming, []agendaDay) {
	slices.SortStableFunc(list, func(a, b upcoming) int { return a.At.Compare(b.At) })
	list = list[:min(len(list), upcomingLen)]
	if len(list) == 0 {
		return nil, nil
	}
	var days []agendaDay
	for _, u := range list[1:] {
		label := dayLabel(u.At.In(loc), now.In(loc))
		if n := len(days); n == 0 || days[n-1].Label != label {
			days = append(days, agendaDay{Label: label})
		}
		last := &days[len(days)-1]
		last.Items = append(last.Items, u)
	}
	return &list[0], days
}

type dashboardData struct {
	DockerDown   bool
	Active       []activeRun // rodando e na fila
	Total        int         // jobs, sem filtro
	Filters      []statusTab
	Filter       string // "", banco, volume ou problema
	Jobs         []jobRow
	Next         *upcoming // o primeiro de todos, em destaque
	Agenda       []agendaDay
	Done         []doneRun // backups que já terminaram
	WeekOK       int       // nos últimos 7 dias
	WeekBad      int
	Destinations []destRow
}

const (
	upcomingLen = 7 // uma semana de um backup diário
	doneLen     = 5 // com o rodapé, dá a mesma altura dos 6 próximos ao lado
)

// isBackup separa os backups das manutenções que versões antigas registravam. Só JobID não basta: excluir um job
// deixa as execuções dele sem JobID.
func isBackup(r store.Run) bool {
	return r.JobID.Valid || !strings.HasPrefix(r.JobName, "Manutenção")
}

// dashboard atende o Painel (/) e a aba Backups (/jobs), que usam os mesmos dados.
func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	jobs, err := s.Store.ListJobs(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	last, _ := s.Store.LastRuns(ctx)
	now := time.Now()
	runs, _ := s.Store.ListRunsSince(ctx, now.AddDate(0, 0, -90))

	d := dashboardData{}
	d.Destinations, _ = s.destRows(ctx)

	types := map[int64]string{}
	for _, j := range jobs {
		types[j.ID] = j.Type
	}
	lastOK, took := map[int64]*store.Run{}, map[int64][]time.Duration{}
	for _, r := range runs { // da mais nova para a mais antiga
		if !isBackup(r) || r.Active() {
			continue
		}
		ok := r.Status == store.StatusSuccess
		if ok {
			if lastOK[r.JobID.Int64] == nil {
				lastOK[r.JobID.Int64] = &r
			}
			took[r.JobID.Int64] = append(took[r.JobID.Int64], r.Duration())
		}
	}

	var coming []upcoming
	dests := map[int64]destRow{}
	refresh := 0
	for _, dr := range d.Destinations {
		dests[dr.ID] = dr
	}
	for _, j := range jobs {
		row := jobRow{Job: j, Next: s.Sched.Next(j.ID), Running: s.Runner.IsActive(j.ID), LastOK: lastOK[j.ID],
			DestName: dests[j.DestinationID].Name, DestKind: dests[j.DestinationID].KindLabel(), DestReady: dests[j.DestinationID].Connected(),
			Offline: j.Server != "" && !s.Fleet.Online(j.Server)}
		since := j.UpdatedAt // mudar o horário ou reativar o job recomeça a conta
		if l, ok := last[j.ID]; ok {
			row.Last = &l
			if l.Status == store.StatusFailed {
				row.Problem = explain(l.Error, j)
			}
			since = later(since, later(l.StartedAt, l.FinishedAt.Time))
		}
		if t := took[j.ID]; len(t) > 0 {
			slices.Sort(t)
			row.Typical = t[len(t)/2]
		}
		if row.Running {
			refresh = 5
		}
		if j.Enabled {
			if !row.Running {
				row.Missed = s.Sched.Missed(j.CronExpr, since, now)
			}
			next, _ := s.Sched.Preview(j.CronExpr, upcomingLen)
			for _, t := range next {
				coming = append(coming, upcoming{At: t, Row: row})
			}
		}
		d.Jobs = append(d.Jobs, row)
	}
	// O que pede atenção vem primeiro.
	order := map[string]int{"bad": 0, "warn": 1, "busy": 2, "ok": 3, "off": 4}
	slices.SortStableFunc(d.Jobs, func(a, b jobRow) int { return cmp.Compare(order[a.Tone()], order[b.Tone()]) })

	if slices.ContainsFunc(jobs, func(j store.Job) bool { return j.Server == "" }) {
		_, err := s.cachedContainers(ctx)
		d.DockerDown = err != nil
	}

	d.Total = len(d.Jobs)
	if r.URL.Path == "/jobs" {
		d.applyFilter(r.URL.Query().Get("tipo"))
		s.render(w, r, "jobs", page{Title: "Backups", Refresh: refresh, Data: d})
		return
	}

	d.Active = s.activeRuns(ctx, runs, jobs, dests, lastOK)
	d.Next, d.Agenda = agenda(coming, now, s.Cfg.Location)
	for _, r := range runs {
		if !isBackup(r) || r.Active() {
			continue
		}
		if len(d.Done) < doneLen {
			d.Done = append(d.Done, doneRun{Run: r, Type: types[r.JobID.Int64]})
		}
		if r.StartedAt.After(now.AddDate(0, 0, -7)) {
			if r.Status == store.StatusSuccess {
				d.WeekOK++
			} else if !runner.WasCancelled(r) {
				d.WeekBad++
			}
		}
	}
	s.render(w, r, "dashboard", page{Title: "Painel", Refresh: refresh, Data: d})
}

// applyFilter conta os jobs de cada filtro e deixa só os do escolhido.
func (d *dashboardData) applyFilter(chosen string) {
	all := d.Jobs
	for _, f := range []struct {
		key, label string
		match      func(jobRow) bool
	}{
		{"", "Todos", func(jobRow) bool { return true }},
		{"banco", "Bancos de dados", func(j jobRow) bool { return j.Job.Type != store.TypeVolume }},
		{"volume", "Volumes", func(j jobRow) bool { return j.Job.Type == store.TypeVolume }},
		{"problema", "Com problema", func(j jobRow) bool { t := j.Tone(); return t == "bad" || t == "warn" }},
	} {
		var rows []jobRow
		for _, j := range all {
			if f.match(j) {
				rows = append(rows, j)
			}
		}
		url := "/jobs"
		if f.key != "" {
			url += "?tipo=" + f.key
		}
		d.Filters = append(d.Filters, statusTab{Label: f.label, Status: f.key, URL: url, Count: len(rows)})
		if f.key == chosen {
			d.Filter, d.Jobs = f.key, rows
		}
	}
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// humanWhen: "hoje às 02:00", "amanhã às 02:00", "seg 22/12 às 02:00".
func humanWhen(t time.Time, loc *time.Location) string {
	if t.IsZero() {
		return "—"
	}
	t, now := t.In(loc), time.Now().In(loc)
	y1, m1, d1 := t.Date()
	day := func(n int) bool {
		y, m, d := now.AddDate(0, 0, n).Date()
		return y == y1 && m == m1 && d == d1
	}
	switch {
	case day(0):
		return "hoje às " + t.Format("15:04")
	case day(1):
		return "amanhã às " + t.Format("15:04")
	case day(-1):
		return "ontem às " + t.Format("15:04")
	}
	return localizeWeekdays([]string{t.Format("Mon 02/01")})[0] + " às " + t.Format("15:04")
}

// humanUntil: "em 5 min", "em 8 h", "em 3 dias".
func humanUntil(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "agora"
	case d < time.Hour:
		return fmt.Sprintf("em %d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("em %d h", int(d.Hours()))
	}
	return fmt.Sprintf("em %d dias", int(d.Hours()/24))
}

// containerCache evita consultar o Docker a cada atualização ao vivo: durante
// um backup o painel se atualiza várias vezes por segundo.
type containerCache struct {
	sync.Mutex
	at   time.Time
	list []source.Container
	err  error
}

func (s *Server) cachedContainers(ctx context.Context) ([]source.Container, error) {
	c := &s.containers
	c.Lock()
	defer c.Unlock()
	if time.Since(c.at) > 3*time.Second {
		// Sem o cancelamento da página: sair dela não pode gravar um erro no cache.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
		defer cancel()
		c.list, c.err = s.listContainers(ctx, "")
		c.at = time.Now()
	}
	return c.list, c.err
}
