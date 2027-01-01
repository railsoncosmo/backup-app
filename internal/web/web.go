// Package web é o painel: HTML renderizado no servidor (html/template),
// CSS/JS mínimos embutidos no binário. Sem build de frontend.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/config"
	"github.com/railsoncosmo/hub-backup/internal/dest"
	"github.com/railsoncosmo/hub-backup/internal/fleet"
	"github.com/railsoncosmo/hub-backup/internal/notify"
	"github.com/railsoncosmo/hub-backup/internal/runner"
	"github.com/railsoncosmo/hub-backup/internal/scheduler"
	"github.com/railsoncosmo/hub-backup/internal/source"
	"github.com/railsoncosmo/hub-backup/internal/store"
	"github.com/railsoncosmo/hub-backup/internal/vault"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static/*
var staticFS embed.FS

type Server struct {
	Cfg    *config.Config
	Store  *store.Store
	Runner *runner.Runner
	Sched  *scheduler.Scheduler
	Vault  *vault.Vault
	Docker source.Docker
	Dest   *dest.Service
	Fleet  *fleet.Hub // os outros servidores; nil = nenhum
	Notify *notify.Service
	// SelfName é o container onde o painel roda, se for o caso.
	SelfName string
	access   *access
	servers  *serverTools
	pages    map[string]*template.Template

	containers containerCache
}

func New(cfg *config.Config, st *store.Store, r *runner.Runner, sc *scheduler.Scheduler, vt *vault.Vault, ds *dest.Service) (*Server, error) {
	s := &Server{Cfg: cfg, Store: st, Runner: r, Sched: sc, Vault: vt, Docker: source.Docker{Bin: cfg.DockerBin}, Dest: ds, access: newAccess(), servers: newServerTools()}
	pages, err := ParseTemplates(cfg.Location)
	if err != nil {
		return nil, err
	}
	s.pages = pages
	return s, nil
}

// ParseTemplates é exportado para o teste de renderização.
func ParseTemplates(loc *time.Location) (map[string]*template.Template, error) {
	funcs := template.FuncMap{
		"dt": func(t time.Time) string {
			if t.IsZero() {
				return "—"
			}
			return t.In(loc).Format("02/01/2006 15:04")
		},
		"clock": func(t time.Time) string { return t.In(loc).Format("15:04:05") },
		"hour":  func(t time.Time) string { return t.In(loc).Format("15:04") },
		"until": func(t time.Time) string { return humanUntil(time.Until(t)) },
		"since": func(t time.Time) string { return humanSince(time.Since(t)) },
		"dur": func(d time.Duration) string {
			d = d.Round(time.Second)
			if d < time.Minute {
				return d.String()
			}
			return strings.TrimSuffix(d.Round(time.Minute).String(), "0s")
		},
		"bytes":     runner.HumanBytes,
		"pct":       func(p float64) string { return fmt.Sprintf("%.0f%%", p*100) },
		"status":    statusLabel,
		"join":      strings.Join,
		"list":      func(v ...string) []string { return v },
		"hasPrefix": strings.HasPrefix,
		"lower":     strings.ToLower,
		"when":      func(t time.Time) string { return humanWhen(t, loc) },
		"cronDesc":  scheduler.Describe,
		"destKind":  func(k string) string { return dest.KindLabels[k] },
		"typeLabel": func(t string) string {
			return map[string]string{store.TypeVolume: "Volumes Docker", store.TypePostgres: "PostgreSQL",
				store.TypeMySQL: "MySQL/MariaDB", store.TypeMongo: "MongoDB"}[t]
		},
	}
	out := map[string]*template.Template{}
	for _, p := range []string{"login", "dashboard", "jobs", "job_form", "job", "runs", "run", "containers", "destination_form", "connection_delete", "profile", "connections", "container", "restore", "run_log", "two_factor", "account_form", "welcome", "telegram", "servers", "server_new", "server"} {
		t, err := template.New("layout.html").Funcs(funcs).ParseFS(templateFS, "templates/layout.html", "templates/"+p+".html")
		if err != nil {
			return nil, fmt.Errorf("template %s: %w", p, err)
		}
		out[p] = t
	}
	return out, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(staticFS, "static")
	staticSrv := http.StripPrefix("/static/", http.FileServerFS(static))
	mux.Handle("GET /static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache") // sempre o CSS/JS da versão que está rodando
		staticSrv.ServeHTTP(w, r)
	}))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("GET /login", s.loginPage)
	mux.HandleFunc("POST /login", s.loginSubmit)
	mux.HandleFunc("GET /login/code", s.loginCodePage)
	mux.HandleFunc("POST /login/code", s.loginCodeSubmit)
	mux.HandleFunc("GET /oauth/google/callback", s.googleCallback) // público: valida o state assinado
	// Agentes: cada um se identifica com o código de instalação ou com o próprio token.
	mux.HandleFunc("GET /agent/install.sh", s.agentInstall)
	mux.HandleFunc("GET /agent/bin/{target}", s.agentDownload)
	mux.HandleFunc("POST /agent/enroll", s.agentEnroll)
	mux.HandleFunc("GET /agent/ws", s.agentWS)
	mux.HandleFunc("POST "+fleet.UploadPath, s.agentUpload) // com um passe que só vale durante o backup

	priv := http.NewServeMux()
	priv.HandleFunc("POST /logout", s.logout)
	priv.HandleFunc("GET "+setupPath, s.setupPage)
	priv.HandleFunc("POST "+setupPath, s.setupSave)
	priv.HandleFunc("GET /{$}", s.dashboard)
	priv.HandleFunc("GET /jobs", s.dashboard)
	priv.HandleFunc("GET /jobs/new", s.jobNew)
	priv.HandleFunc("POST /jobs", s.jobSave)
	priv.HandleFunc("GET /jobs/{id}", s.jobDetail)
	priv.HandleFunc("GET /jobs/{id}/edit", s.jobEdit)
	priv.HandleFunc("POST /jobs/{id}", s.jobSave)
	priv.HandleFunc("POST /jobs/{id}/run", s.jobRun)
	priv.HandleFunc("POST /jobs/{id}/toggle", s.jobToggle)
	priv.HandleFunc("POST /jobs/{id}/delete", s.jobDelete)
	// Endereços antigos, de quando havia a aba Destinos.
	priv.Handle("GET /destinations", http.RedirectHandler("/connections", http.StatusSeeOther))
	priv.Handle("GET /destinations/", http.RedirectHandler("/connections", http.StatusSeeOther))
	priv.HandleFunc("GET /connections/new", s.destNew)
	priv.HandleFunc("POST /connections", s.destSave)
	priv.HandleFunc("GET /connections/{id}/edit", s.destEdit)
	priv.HandleFunc("POST /connections/{id}", s.destSave)
	priv.HandleFunc("POST /connections/{id}/test", s.destTest)
	priv.HandleFunc("POST /connections/{id}/default", s.destMakeDefault)
	priv.HandleFunc("GET /connections/{id}/delete", s.destDeletePage)
	priv.HandleFunc("POST /connections/{id}/delete", s.destDelete)
	priv.HandleFunc("GET /connections/{id}/google", s.googleStart)
	priv.HandleFunc("GET /profile", s.profilePage)
	priv.HandleFunc("POST /profile/sessions/revoke", s.sessionRevoke)
	priv.HandleFunc("GET /profile/2fa", s.twoFactorPage)
	priv.HandleFunc("POST /profile/2fa/start", s.twoFactorStart)
	priv.HandleFunc("POST /profile/2fa/enable", s.twoFactorEnable)
	priv.HandleFunc("GET /profile/2fa/disable", s.accountPage("disable"))
	priv.HandleFunc("POST /profile/2fa/disable", s.twoFactorDisable)
	priv.HandleFunc("GET /profile/2fa/codes", s.accountPage("codes"))
	priv.HandleFunc("POST /profile/2fa/codes", s.twoFactorCodes)
	priv.HandleFunc("GET /profile/telegram", s.telegramPage)
	priv.HandleFunc("POST /profile/telegram/bot", s.telegramBot)
	priv.HandleFunc("POST /profile/telegram/find", s.telegramFind)
	priv.HandleFunc("POST /profile/telegram/chat", s.telegramChat)
	priv.HandleFunc("POST /profile/telegram/messages", s.telegramMessages)
	priv.HandleFunc("POST /profile/telegram/delete", s.telegramDelete)
	priv.HandleFunc("GET /profile/password", s.accountPage("password"))
	priv.HandleFunc("POST /profile/password", s.passwordChange)
	priv.HandleFunc("GET /connections", s.connectionsPage)
	priv.HandleFunc("GET /runs", s.runsPage)
	priv.HandleFunc("GET /runs/{id}", s.runPage)
	priv.HandleFunc("GET /runs/{id}/log", s.runPage)
	priv.HandleFunc("POST /runs/{id}/cancel", s.runCancel)
	priv.HandleFunc("GET /runs/{id}/download", s.runDownload)
	priv.HandleFunc("GET /runs/{id}/restore", s.runRestore)
	priv.HandleFunc("GET /servers", s.serversPage)
	priv.HandleFunc("GET /servers/new", s.serverNew)
	priv.HandleFunc("POST /servers", s.serverCreate)
	priv.HandleFunc("GET /servers/{name}", s.serverPage)
	priv.HandleFunc("POST /servers/{name}/code", s.serverCode)
	priv.HandleFunc("POST /servers/{name}/revoke", s.serverRevoke)
	priv.HandleFunc("POST /servers/{name}/delete", s.serverDelete)
	priv.HandleFunc("GET /containers", s.containersPage)
	priv.HandleFunc("GET /containers/{name}", s.containerPage)
	priv.HandleFunc("GET /containers/{name}/usage", s.containerUsage)
	priv.HandleFunc("GET /api/cron-preview", s.cronPreview)
	priv.HandleFunc("GET /api/containers", s.apiContainers)
	priv.HandleFunc("GET /ws", s.ws)
	mux.Handle("/", s.requireAuth(s.announce(priv)))

	return s.securityHeaders(mux)
}

// ---------- página ----------

type page struct {
	Title     string
	User      string
	Flash     string
	FlashTone string // ok, warn ou bad
	Error     string
	Refresh   int // segundos; >0 recarrega a página em andamento, só em navegador sem JS (ver live.go)
	Data      any
	Theme     string // light, dark ou vazio (segue o sistema)
	Path      string // página atual, para destacar o item do menu
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, name string, p page) {
	p.User, _ = r.Context().Value(userKey{}).(string)
	p.Path = r.URL.Path
	p.Theme = themeOf(r)
	if p.Flash == "" && !isLive(r) { // o aviso é da próxima navegação, não da atualização ao vivo
		p.Flash = popFlash(w, r)
	}
	p.Flash, p.FlashTone = flashTone(p.Flash)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.pages[name].ExecuteTemplate(w, "layout", p); err != nil {
		log.Printf("render %s: %v", name, err)
	}
}

// ---------- autenticação ----------

type userKey struct{}

// ---------- jobs ----------

type jobForm struct {
	Job            store.Job
	Volumes        string
	StopContainers string
	Errors         map[string]string
	Preview        []time.Time
	IsNew          bool

	// Só no "Novo job": containers da máquina para preencher o formulário.
	Containers    []source.Container
	ContainersErr string
	Selected      string // container escolhido no select

	Destinations []dest.Decoded
	Servers      []guideTab // vazio = só existe a máquina do painel
}

func (s *Server) jobNew(w http.ResponseWriter, r *http.Request) {
	f := jobForm{IsNew: true, Job: store.Job{Type: store.TypeVolume, CronExpr: "0 2 * * *", Enabled: true, KeepDays: 7}}
	var err error
	if f.Job.Server, f.Servers, err = s.pickServer(r, "/jobs/new"); err != nil {
		s.fail(w, err)
		return
	}
	s.loadContainers(r.Context(), &f)
	f.Destinations, _ = s.Dest.List(r.Context())
	for _, d := range f.Destinations {
		if d.IsDefault {
			f.Job.DestinationID = d.ID
		}
	}
	// /jobs/new?container=nome (vindo da página Containers): já chega preenchido.
	if name := r.URL.Query().Get("container"); name != "" {
		for _, c := range f.Containers {
			if c.Name == name {
				f.Selected = c.Name
				applyContainer(&f, c)
			}
		}
	}
	f.Preview, _ = s.Sched.Preview(f.Job.CronExpr, 3)
	s.render(w, r, "job_form", page{Title: "Cadastrar novo backup", Data: f})
}

// loadContainers preenche o select do formulário. Se o Docker não responder,
// o formulário continua funcionando com os campos digitados à mão.
func (s *Server) loadContainers(ctx context.Context, f *jobForm) {
	cs, err := s.listContainers(ctx, f.Job.Server)
	if err != nil {
		f.ContainersErr = err.Error()
		return
	}
	f.Containers = cs
}

// listContainers esconde os containers temporários do próprio app.
func (s *Server) listContainers(ctx context.Context, server string) ([]source.Container, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cs, err := s.machine(server).ListContainers(ctx)
	return slices.DeleteFunc(cs, func(c source.Container) bool {
		return strings.HasPrefix(c.Name, vault.Prefix)
	}), err
}

// applyContainer faz no servidor o mesmo que o app.js faz ao trocar o select.
func applyContainer(f *jobForm, c source.Container) {
	f.Job.Type = c.Kind
	if c.Kind == store.TypeVolume {
		f.Job.Name = "Volumes " + c.Name
		f.Volumes = strings.Join(c.Volumes, ", ")
		return
	}
	f.Job.Name = "Dump " + c.Name
	f.Job.Spec.Container = c.Name
	f.Job.Spec.DBUser = c.DBUser
}

func (s *Server) jobEdit(w http.ResponseWriter, r *http.Request) {
	job, ok := s.loadJob(w, r)
	if !ok {
		return
	}
	f := jobForm{Job: job, Volumes: strings.Join(job.Spec.Volumes, ", "), StopContainers: strings.Join(job.Spec.StopContainers, ", ")}
	f.Destinations, _ = s.Dest.List(r.Context())
	f.Preview, _ = s.Sched.Preview(job.CronExpr, 3)
	s.render(w, r, "job_form", page{Title: "Editar " + job.Name, Data: f})
}

func (s *Server) jobSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var job store.Job
	if idStr := r.PathValue("id"); idStr != "" {
		var ok bool
		if job, ok = s.loadJob(w, r); !ok {
			return
		}
	}
	origType := job.Type
	f := jobForm{IsNew: job.ID == 0, Errors: map[string]string{},
		Volumes: r.PostFormValue("volumes"), StopContainers: r.PostFormValue("stop_containers")}
	job.Name = strings.TrimSpace(r.PostFormValue("name"))
	job.Type = r.PostFormValue("type")
	job.CronExpr = strings.TrimSpace(r.PostFormValue("cron_expr"))
	job.Enabled = r.PostFormValue("enabled") == "on"
	job.KeepDays, _ = strconv.Atoi(r.PostFormValue("keep_days"))
	job.DestinationID, _ = strconv.ParseInt(r.PostFormValue("destination_id"), 10, 64)
	f.Destinations, _ = s.Dest.List(ctx)
	destOK := false
	for _, d := range f.Destinations {
		destOK = destOK || d.ID == job.DestinationID
	}
	if !destOK {
		f.Errors["destination_id"] = "Escolha para onde enviar o backup."
	}
	job.Spec = store.JobSpec{
		Volumes:        splitList(f.Volumes),
		StopContainers: splitList(f.StopContainers),
		Container:      strings.TrimSpace(r.PostFormValue("container")),
		DBUser:         strings.TrimSpace(r.PostFormValue("db_user")),
		DBName:         strings.TrimSpace(r.PostFormValue("db_name")),
	}

	if job.Name == "" || len(job.Name) > 80 {
		f.Errors["name"] = "Informe um nome (até 80 caracteres)."
	}
	if err := scheduler.Validate(job.CronExpr); err != nil {
		f.Errors["cron_expr"] = "Expressão cron inválida: " + err.Error()
	}
	if job.KeepDays < 1 || job.KeepDays > 3650 {
		f.Errors["keep_days"] = "Retenção deve ser entre 1 e 3650 dias."
	}
	switch job.Type {
	case store.TypeVolume:
		job.Spec.Container, job.Spec.DBUser, job.Spec.DBName = "", "", ""
		if len(job.Spec.Volumes) == 0 {
			f.Errors["volumes"] = "Informe pelo menos um volume."
		}
		for _, v := range append(append([]string{}, job.Spec.Volumes...), job.Spec.StopContainers...) {
			if !source.ValidName(v) {
				f.Errors["volumes"] = fmt.Sprintf("Nome inválido: %q", v)
			}
		}
		for _, c := range job.Spec.StopContainers {
			if job.Server == "" && s.Docker.IsSelf(r.Context(), c) {
				f.Errors["stop_containers"] = c + " é o container deste painel. Se ele parar, o backup para junto."
			}
		}
	case store.TypePostgres, store.TypeMySQL, store.TypeMongo:
		job.Spec.Volumes, job.Spec.StopContainers = nil, nil
		if !source.ValidName(job.Spec.Container) {
			f.Errors["container"] = "Informe o nome do container do banco."
		}
		for field, v := range map[string]string{"db_user": job.Spec.DBUser, "db_name": job.Spec.DBName} {
			if v != "" && !source.ValidName(v) {
				f.Errors[field] = "Use apenas letras, números, ponto, hífen e sublinhado."
			}
		}
	default:
		f.Errors["type"] = "Tipo inválido."
	}
	// A pasta do job guarda um tipo de arquivo só: trocar o tipo misturaria backups diferentes.
	if job.ID != 0 && job.Type != origType {
		f.Errors["type"] = "Não é possível mudar o tipo de um job existente. Crie um job novo."
	}

	f.Job = job
	if f.IsNew {
		job.Server = r.PostFormValue("server")
		if servers, err := s.Store.ListServers(ctx); err != nil {
			s.fail(w, err)
			return
		} else if len(servers) > 0 {
			ok := job.Server == ""
			f.Servers = []guideTab{{"Esta máquina", "", ok}}
			for _, x := range servers {
				f.Servers = append(f.Servers, guideTab{x.Name, x.Name, x.Name == job.Server})
				ok = ok || x.Name == job.Server
			}
			if !ok {
				f.Errors["server"] = "Este servidor não existe mais. Escolha outro."
				job.Server = ""
			}
		} else {
			job.Server = ""
		}
		f.Job = job
		// O container de origem é obrigatório quando o Docker lista containers;
		// se não listar (Docker fora do ar), o formulário manual continua valendo.
		f.Selected = r.PostFormValue("source_container")
		s.loadContainers(ctx, &f)
		found := false
		for _, c := range f.Containers {
			found = found || c.Name == f.Selected
		}
		if len(f.Containers) > 0 && !found {
			f.Errors["source_container"] = "Selecione o container de origem."
		}
	}
	if len(job.Spec.StopContainers) > 0 && job.Server != "" {
		var info fleet.Info
		if x, err := s.Store.GetServer(ctx, job.Server); err == nil && json.Unmarshal([]byte(x.Info), &info) == nil && info.Isolated && !info.CanStop {
			f.Errors["stop_containers"] = "Este servidor não permite parar containers. Deixe em branco ou reinstale o agente nele com --permitir-parada."
		}
	}
	if len(f.Errors) > 0 {
		f.Preview, _ = s.Sched.Preview(job.CronExpr, 3)
		s.render(w, r, "job_form", page{Title: "Job", Flash: "⚠ Corrija os campos destacados.", Data: f})
		return
	}
	if err := s.Store.SaveJob(ctx, &job); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			f.Errors["name"] = "Já existe um job com esse nome."
			s.render(w, r, "job_form", page{Title: "Job", Flash: "⚠ Corrija os campos destacados.", Data: f})
			return
		}
		s.fail(w, err)
		return
	}
	s.reload(ctx)
	if s.needsConnect(w, r, job, "Job salvo.") {
		return
	}
	if r.PostFormValue("then") == "run" {
		if runID, err := s.Runner.Trigger(job.ID, store.TriggerManual); err == nil {
			http.Redirect(w, r, fmt.Sprintf("/runs/%d", runID), http.StatusSeeOther)
			return
		}
	}
	setFlash(w, "Job salvo. Agendamento atualizado.")
	http.Redirect(w, r, fmt.Sprintf("/jobs/%d", job.ID), http.StatusSeeOther)
}

// needsConnect leva à conexão quando falta autorizar o Google: um backup para lá
// falharia. O resto do preparo o próprio backup faz.
func (s *Server) needsConnect(w http.ResponseWriter, r *http.Request, job store.Job, prefix string) bool {
	d, err := s.Dest.Get(r.Context(), job.DestinationID)
	if err != nil || d.Connected() {
		return false
	}
	setFlash(w, "! "+strings.TrimSpace(prefix+" Falta conectar "+d.Name+" com o Google antes do primeiro backup."))
	http.Redirect(w, r, fmt.Sprintf("/connections/%d/edit", d.ID), http.StatusSeeOther)
	return true
}

type jobDetailData struct {
	Job        store.Job
	Dest       *dest.Decoded
	Next       time.Time
	Running    bool
	Runs       []store.Run
	Folder     string
	Listed     bool // a lista de arquivos foi pedida
	Backups    []runner.Backup
	BackupsErr string
}

func (s *Server) jobDetail(w http.ResponseWriter, r *http.Request) {
	job, ok := s.loadJob(w, r)
	if !ok {
		return
	}
	d := jobDetailData{Job: job, Next: s.Sched.Next(job.ID), Running: s.Runner.IsActive(job.ID)}
	if dd, err := s.Dest.Get(r.Context(), job.DestinationID); err == nil {
		d.Dest = &dd
	}
	d.Runs, _ = s.Store.ListRuns(r.Context(), job.ID, 30)
	target, _, err := s.Dest.TargetFor(r.Context(), job.DestinationID)
	if err == nil {
		d.Folder = s.Runner.Folder(target, job)
	}
	if r.URL.Query().Get("arquivos") == "1" && !isLive(r) { // consulta demorada: não repete a cada evento
		d.Listed = true
		var files []vault.File
		if err == nil {
			ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
			defer cancel()
			files, err = s.Vault.List(ctx, target, d.Folder)
		}
		if err != nil {
			d.BackupsErr = err.Error()
		}
		d.Backups = runner.Backups(files, job, s.Cfg.Location)
	}
	refresh := 0
	if d.Running {
		refresh = 5
	}
	s.render(w, r, "job", page{Title: job.Name, Refresh: refresh, Data: d})
}

func (s *Server) jobRun(w http.ResponseWriter, r *http.Request) {
	job, ok := s.loadJob(w, r)
	if !ok {
		return
	}
	if s.needsConnect(w, r, job, "") {
		return
	}
	runID, err := s.Runner.Trigger(job.ID, store.TriggerManual)
	if errors.Is(err, runner.ErrAlreadyActive) {
		setFlash(w, "! Esse job já está na fila ou executando.")
		http.Redirect(w, r, fmt.Sprintf("/jobs/%d", job.ID), http.StatusSeeOther)
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/runs/%d", runID), http.StatusSeeOther)
}

func (s *Server) jobToggle(w http.ResponseWriter, r *http.Request) {
	job, ok := s.loadJob(w, r)
	if !ok {
		return
	}
	if err := s.Store.SetJobEnabled(r.Context(), job.ID, !job.Enabled); err != nil {
		s.fail(w, err)
		return
	}
	s.reload(r.Context())
	if job.Enabled {
		setFlash(w, "Agendamento pausado.")
	} else {
		setFlash(w, "Agendamento ativado.")
	}
	http.Redirect(w, r, backTo(r, "/"), http.StatusSeeOther)
}

func (s *Server) jobDelete(w http.ResponseWriter, r *http.Request) {
	job, ok := s.loadJob(w, r)
	if !ok {
		return
	}
	if s.Runner.IsActive(job.ID) {
		setFlash(w, "⚠ Não é possível excluir um job em execução.")
		http.Redirect(w, r, fmt.Sprintf("/jobs/%d", job.ID), http.StatusSeeOther)
		return
	}
	if err := s.Store.DeleteJob(r.Context(), job.ID); err != nil {
		s.fail(w, err)
		return
	}
	s.reload(r.Context())
	setFlash(w, "Backup excluído. Os arquivos já enviados continuam na conta.")
	http.Redirect(w, r, "/jobs", http.StatusSeeOther)
}

// ---------- histórico ----------

type runData struct {
	Run     store.Run
	Problem *problem
	Active  *activeRun // só enquanto roda
	Steps   []step
	JobGone bool // o job já foi excluído
	Logs    []store.LogLine
}

func (s *Server) runPage(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	run, err := s.Store.GetRun(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	logs, _ := s.Store.ListLogs(r.Context(), id)
	refresh := 0
	if run.Active() {
		refresh = 3
	}
	d := runData{Run: run, Logs: logs, Steps: runSteps(run, logs)}
	job, err := s.Store.GetJob(r.Context(), run.JobID.Int64)
	d.JobGone = err != nil
	if run.Active() {
		a := s.activeRun(run, job, logs, 0)
		if !d.JobGone {
			ok, _ := s.Store.FindRuns(r.Context(), store.RunFilter{JobID: job.ID, Status: store.StatusSuccess}, 1, 0)
			if len(ok) > 0 {
				a = s.activeRun(run, job, logs, ok[0].BytesTotal)
			}
		}
		d.Active = &a
	}
	if !run.Active() && run.Status != store.StatusSuccess {
		d.Problem = explain(run.Error, job)
	}
	name := "run"
	if strings.HasSuffix(r.URL.Path, "/log") { // só o log: o app.js abre num modal
		name = "run_log"
	}
	s.render(w, r, name, page{Title: fmt.Sprintf("Execução #%d", id), Refresh: refresh, Data: d})
}

// ---------- API do formulário ----------

func (s *Server) cronPreview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	next, err := s.Sched.Preview(r.URL.Query().Get("expr"), 5)
	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
		return
	}
	out := make([]string, len(next))
	for i, t := range next {
		out[i] = t.Format("Mon 02/01/2006 15:04")
	}
	json.NewEncoder(w).Encode(map[string]any{"next": localizeWeekdays(out), "desc": scheduler.Describe(r.URL.Query().Get("expr"))})
}

// apiContainers alimenta o botão "Atualizar containers" do formulário.
func (s *Server) apiContainers(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	cs, err := s.listContainers(r.Context(), r.URL.Query().Get("servidor"))
	out := map[string]any{"containers": cs}
	if err != nil {
		out["error"] = err.Error()
	}
	if cs == nil {
		out["containers"] = []source.Container{}
	}
	json.NewEncoder(w).Encode(out)
}

// ---------- utilidades ----------

func (s *Server) loadJob(w http.ResponseWriter, r *http.Request) (store.Job, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return store.Job{}, false
	}
	job, err := s.Store.GetJob(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return job, false
	}
	if err != nil {
		s.fail(w, err)
		return job, false
	}
	return job, true
}

func (s *Server) reload(ctx context.Context) {
	if err := s.Sched.Reload(ctx); err != nil {
		log.Printf("recarregando agendador: %v", err)
	}
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	log.Printf("erro: %v", err)
	http.Error(w, "erro interno: "+err.Error(), http.StatusInternalServerError)
}

func statusLabel(s string) string {
	return map[string]string{store.StatusQueued: "Na fila", store.StatusRunning: "Executando",
		store.StatusSuccess: "Sucesso", store.StatusFailed: "Falha", store.StatusInterrupted: "Interrompido"}[s]
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '\n' || r == ' ' }) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func humanSince(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "agora"
	case d < time.Hour:
		return fmt.Sprintf("há %d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("há %d h", int(d.Hours()))
	default:
		return fmt.Sprintf("há %d dias", int(d.Hours()/24))
	}
}

func localizeWeekdays(in []string) []string {
	r := strings.NewReplacer("Mon", "seg", "Tue", "ter", "Wed", "qua", "Thu", "qui", "Fri", "sex", "Sat", "sáb", "Sun", "dom")
	for i := range in {
		in[i] = r.Replace(in[i])
	}
	return in
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		origin = r.Header.Get("Referer")
	}
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	return err == nil && u.Host == r.Host
}

func backTo(r *http.Request, fallback string) string {
	if ref, err := url.Parse(r.Header.Get("Referer")); err == nil && ref.Host == r.Host && ref.Path != "" {
		return ref.RequestURI()
	}
	return fallback
}

// setFlash deixa um aviso para a próxima página, que o mostra num toast. O começo do
// texto dá o tom: "⚠ " é falha, "! " pede atenção, e o resto é sucesso.
func setFlash(w http.ResponseWriter, msg string) {
	http.SetCookie(w, &http.Cookie{Name: "bk_flash", Value: url.QueryEscape(msg), Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
}

func flashTone(msg string) (text, tone string) {
	if t, ok := strings.CutPrefix(msg, "⚠ "); ok {
		return t, "bad"
	}
	if t, ok := strings.CutPrefix(msg, "! "); ok {
		return t, "warn"
	}
	return strings.TrimPrefix(msg, "✔ "), "ok"
}

func popFlash(w http.ResponseWriter, r *http.Request) string {
	c, err := r.Cookie("bk_flash")
	if err != nil {
		return ""
	}
	http.SetCookie(w, &http.Cookie{Name: "bk_flash", Value: "", Path: "/", MaxAge: -1})
	msg, _ := url.QueryUnescape(c.Value)
	return msg
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	var hint sync.Once
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if host, _, _ := net.SplitHostPort(r.RemoteAddr); r.Header.Get("X-Forwarded-For") != "" && !s.viaProxy(plainIP(host)) {
			hint.Do(func() {
				log.Printf("ignorando X-Forwarded-For de %s: se ele é o seu proxy reverso, inclua em trusted_proxies na configuração (na imagem Docker, BACKUP_TRUSTED_PROXIES=%s)", host, host)
			})
		}
		h := w.Header()
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:; "+
			"object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self' https://accounts.google.com")
		switch {
		case r.Method != http.MethodPost, r.URL.Path == fleet.UploadPath: // os backups têm limite próprio
		case strings.HasPrefix(r.URL.Path, "/login"): // sem sessão ainda: só cabem usuário e senha
			r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		default:
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		}
		if s.isHTTPS(r) {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}
