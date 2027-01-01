package web

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/auth"
	"github.com/railsoncosmo/hub-backup/internal/fleet"
	"github.com/railsoncosmo/hub-backup/internal/source"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

// Servidores: as máquinas com um agente. A do painel existe sempre e não tem agente.

const enrollTTL = 15 * time.Minute

// reServer é também nome de pasta na conta e do host nos backups.
var reServer = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)

//go:embed install.sh.tmpl
var installScript string

var installTmpl = template.Must(template.New("install").Parse(installScript))

type serverTools struct {
	enroll auth.Limiter

	mu    sync.Mutex
	codes map[string]string // comando ainda válido, para mostrar de novo; o banco só tem o resumo
	sums  map[string]binSum
}

type binSum struct {
	size int64
	at   time.Time
	sum  string
}

// guideTab é uma opção numa fila de botões de escolha.
type guideTab struct {
	Label, URL string
	On         bool
}

func newServerTools() *serverTools {
	return &serverTools{enroll: auth.Limiter{Max: 10}, codes: map[string]string{}, sums: map[string]binSum{}}
}

type serverRow struct {
	store.Server
	Online bool
	Info   fleet.Info
	Jobs   int
	Code   string // comando de instalação ainda válido
}

// State: online, waiting (comando gerado), offline ou none (sem acesso).
func (x serverRow) State() string {
	switch {
	case x.Online:
		return "online"
	case x.Code != "":
		return "waiting"
	case x.Enrolled:
		return "offline"
	}
	return "none"
}

func (s *Server) serverRow(x store.Server, jobs []store.Job) serverRow {
	row := serverRow{Server: x, Online: s.Fleet.Online(x.Name)}
	_ = json.Unmarshal([]byte(x.Info), &row.Info)
	for _, j := range jobs {
		if j.Server == x.Name {
			row.Jobs++
		}
	}
	if time.Now().Before(x.CodeExpires) {
		s.servers.mu.Lock()
		row.Code = s.servers.codes[x.Name]
		s.servers.mu.Unlock()
	}
	return row
}

type serversData struct {
	Host      string
	LocalJobs int
	Rows      []serverRow
}

func (s *Server) serversPage(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListServers(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	jobs, _ := s.Store.ListJobs(r.Context())
	d := serversData{Host: s.Cfg.Host}
	for _, j := range jobs {
		if j.Server == "" {
			d.LocalJobs++
		}
	}
	for _, x := range list {
		d.Rows = append(d.Rows, s.serverRow(x, jobs))
	}
	s.render(w, r, "servers", page{Title: "Servidores", Data: d})
}

type serverForm struct{ Name, Error string }

func (s *Server) serverNew(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "server_new", page{Title: "Adicionar servidor", Data: serverForm{}})
}

func (s *Server) serverCreate(w http.ResponseWriter, r *http.Request) {
	f := serverForm{Name: strings.TrimSpace(r.PostFormValue("name"))}
	name := store.Slug(f.Name)
	switch {
	case !reServer.MatchString(name):
		f.Error = "Use de 1 a 40 letras, números ou hífens."
	case name == "new" || name == store.Slug(s.Cfg.Host):
		f.Error = "Este nome já é usado pelo painel. Escolha outro."
	default:
		if _, err := s.Store.GetServer(r.Context(), name); err == nil {
			f.Error = "Já existe um servidor com o nome " + name + "."
		}
	}
	if f.Error != "" {
		w.WriteHeader(http.StatusBadRequest)
		s.render(w, r, "server_new", page{Title: "Adicionar servidor", Data: f})
		return
	}
	if err := s.Store.CreateServer(r.Context(), name); err != nil {
		s.fail(w, err)
		return
	}
	s.issueCode(w, r, name)
}

// issueCode gera um novo comando de instalação e abre a página do servidor.
func (s *Server) issueCode(w http.ResponseWriter, r *http.Request, name string) {
	code := auth.NewToken()
	if err := s.Store.SetServerCode(r.Context(), name, auth.Digest(code), time.Now().Add(enrollTTL)); err != nil {
		s.fail(w, err)
		return
	}
	s.servers.mu.Lock()
	s.servers.codes[name] = code
	s.servers.mu.Unlock()
	http.Redirect(w, r, "/servers/"+name, http.StatusSeeOther)
}

type serverData struct {
	serverRow
	Command string
	Tunnel  string // o painel só responde nesta máquina: comando do túnel para testar
	Plain   bool   // painel sem HTTPS num endereço de rede: o agente recusaria
	Missing bool   // falta gerar os programas do agente
	JobList []store.Job
}

func (s *Server) loadServer(w http.ResponseWriter, r *http.Request) (store.Server, bool) {
	x, err := s.Store.GetServer(r.Context(), r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return x, false
	}
	if err != nil {
		s.fail(w, err)
		return x, false
	}
	return x, true
}

func (s *Server) serverPage(w http.ResponseWriter, r *http.Request) {
	x, ok := s.loadServer(w, r)
	if !ok {
		return
	}
	jobs, _ := s.Store.ListJobs(r.Context())
	d := serverData{serverRow: s.serverRow(x, jobs)}
	for _, j := range jobs {
		if j.Server == x.Name {
			d.JobList = append(d.JobList, j)
		}
	}
	if d.Code != "" {
		base, err := s.panelURL(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		d.Command = "curl -fsSL '" + base + "/agent/install.sh' | sudo sh -s -- '" + base + "' '" + d.Code + "'"
		u, _ := url.Parse(base)
		ip := net.ParseIP(u.Hostname())
		switch {
		case u.Hostname() == "localhost" || ip != nil && ip.IsLoopback():
			port := u.Port()
			if port == "" {
				port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
			}
			_, target, _ := net.SplitHostPort(s.Cfg.Listen)
			if target == "" || s.Cfg.Container { // no container, vale a porta publicada
				target = port
			}
			d.Tunnel = "ssh -R 127.0.0.1:" + port + ":127.0.0.1:" + target + " USUARIO@IP-DO-SERVIDOR"
		case u.Scheme != "https":
			d.Plain = true
		}
		amd, _ := s.agentBinary("amd64")
		arm, _ := s.agentBinary("arm64")
		d.Missing = amd == "" && arm == ""
	}
	s.render(w, r, "server", page{Title: x.Name, Data: d})
}

func (s *Server) serverCode(w http.ResponseWriter, r *http.Request) {
	if x, ok := s.loadServer(w, r); ok {
		s.issueCode(w, r, x.Name)
	}
}

func (s *Server) serverRevoke(w http.ResponseWriter, r *http.Request) {
	x, ok := s.loadServer(w, r)
	if !ok {
		return
	}
	if err := s.Store.RevokeServer(r.Context(), x.Name); err != nil {
		s.fail(w, err)
		return
	}
	s.forgetCode(x.Name)
	s.Fleet.Kick(x.Name)
	setFlash(w, "O servidor "+x.Name+" não acessa mais o painel. Para conectá-lo de novo, gere outro comando.")
	http.Redirect(w, r, "/servers/"+x.Name, http.StatusSeeOther)
}

func (s *Server) serverDelete(w http.ResponseWriter, r *http.Request) {
	x, ok := s.loadServer(w, r)
	if !ok {
		return
	}
	if err := s.Store.DeleteServer(r.Context(), x.Name); err != nil {
		setFlash(w, "⚠ Exclua antes os backups configurados em "+x.Name+".")
		http.Redirect(w, r, "/servers/"+x.Name, http.StatusSeeOther)
		return
	}
	s.forgetCode(x.Name)
	s.Fleet.Kick(x.Name)
	setFlash(w, "Servidor "+x.Name+" excluído. Os backups já enviados continuam guardados.")
	http.Redirect(w, r, "/servers", http.StatusSeeOther)
}

func (s *Server) forgetCode(name string) {
	s.servers.mu.Lock()
	delete(s.servers.codes, name)
	s.servers.mu.Unlock()
}

// ---------- endereços usados pelos agentes (sem sessão) ----------

func (s *Server) agentEnroll(w http.ResponseWriter, r *http.Request) {
	key := limitKey(s.clientIP(r))
	if s.servers.enroll.Take(key) > 0 {
		http.Error(w, "muitas tentativas; espere alguns minutos", http.StatusTooManyRequests)
		return
	}
	var in fleet.EnrollRequest
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<10))
	if err != nil || json.Unmarshal(b, &in) != nil || in.Code == "" {
		http.Error(w, "pedido inválido", http.StatusBadRequest)
		return
	}
	token := auth.NewToken()
	name, err := s.Store.EnrollServer(r.Context(), auth.Digest(in.Code), auth.Digest(token), time.Now())
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "o código venceu ou já foi usado; gere outro comando no painel", http.StatusForbidden)
		return
	}
	if err != nil {
		log.Printf("cadastro de servidor: %v", err)
		http.Error(w, "erro interno", http.StatusInternalServerError)
		return
	}
	s.servers.enroll.Reset(key)
	s.forgetCode(name)
	s.Fleet.Kick(name) // um agente anterior perde o acesso
	log.Printf("servidor %s cadastrado a partir de %s", name, s.clientIP(r))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(fleet.EnrollReply{Name: name, Token: token})
}

func (s *Server) agentWS(w http.ResponseWriter, r *http.Request) {
	if s.Fleet == nil {
		http.NotFound(w, r)
		return
	}
	s.Fleet.ServeHTTP(w, r)
}

func (s *Server) agentUpload(w http.ResponseWriter, r *http.Request) {
	if s.Fleet == nil {
		http.NotFound(w, r)
		return
	}
	s.Fleet.ServeUpload(w, r)
}

func (s *Server) agentInstall(w http.ResponseWriter, _ *http.Request) {
	sums := map[string]string{}
	for _, arch := range []string{"amd64", "arm64"} {
		if p, sum := s.agentBinary(arch); p != "" {
			sums[arch] = sum
		} else {
			sums[arch] = ""
		}
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = installTmpl.Execute(w, sums)
}

func (s *Server) agentDownload(w http.ResponseWriter, r *http.Request) {
	arch, ok := strings.CutPrefix(r.PathValue("target"), "linux-")
	p, _ := s.agentBinary(arch)
	if !ok || p == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeFile(w, r, p)
}

// agentBinary acha o programa do agente para Linux e o resumo dele. Sem o
// arquivo de "make agent", serve o próprio painel, se for do mesmo tipo.
func (s *Server) agentBinary(arch string) (file, sum string) {
	if arch != "amd64" && arch != "arm64" {
		return "", ""
	}
	file = filepath.Join(s.Cfg.AgentsDir(), "hub-backup-linux-"+arch)
	st, err := os.Stat(file)
	if err != nil {
		if runtime.GOOS != "linux" || runtime.GOARCH != arch {
			return "", ""
		}
		if file, err = os.Executable(); err != nil {
			return "", ""
		}
		if st, err = os.Stat(file); err != nil {
			return "", ""
		}
	}
	s.servers.mu.Lock()
	defer s.servers.mu.Unlock()
	if c := s.servers.sums[file]; c.sum != "" && c.size == st.Size() && c.at.Equal(st.ModTime()) {
		return file, c.sum
	}
	f, err := os.Open(file)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", ""
	}
	sum = hex.EncodeToString(h.Sum(nil))
	s.servers.sums[file] = binSum{st.Size(), st.ModTime(), sum}
	return file, sum
}

// ---------- utilidades ----------

var reHost = regexp.MustCompile(`^[A-Za-z0-9.-]+(:[0-9]+)?$|^\[[0-9a-fA-F:]+\](:[0-9]+)?$`)

// panelURL é o endereço por onde a pessoa abriu o painel. Vai parar num comando
// de terminal, então só aceita caracteres de endereço.
func (s *Server) panelURL(r *http.Request) (string, error) {
	if !reHost.MatchString(r.Host) {
		return "", errors.New("endereço do painel inválido")
	}
	if s.isHTTPS(r) {
		return "https://" + r.Host, nil
	}
	return "http://" + r.Host, nil
}

// machine é onde se consultam os containers: o Docker local ou um agente.
type machine interface {
	ListContainers(context.Context) ([]source.Container, error)
	Inspect(context.Context, string) (*source.Details, error)
	Usage(context.Context, string) (*source.Usage, error)
}

func (s *Server) machine(server string) machine {
	if server == "" {
		return s.Docker
	}
	return s.Fleet.Machine(server)
}

// pickServer lê ?servidor= e monta as abas, uma por servidor. Sem outros
// servidores não há abas.
func (s *Server) pickServer(r *http.Request, path string) (string, []guideTab, error) {
	list, err := s.Store.ListServers(r.Context())
	if err != nil || len(list) == 0 {
		return "", nil, err
	}
	want := r.URL.Query().Get("servidor")
	tabs, server := []guideTab{{"Esta máquina", path, false}}, ""
	for _, x := range list {
		on := x.Name == want
		if on {
			server = x.Name
		}
		tabs = append(tabs, guideTab{x.Name, path + "?servidor=" + x.Name, on})
	}
	tabs[0].On = server == ""
	return server, tabs, nil
}

func serverQuery(name string) string {
	if name == "" {
		return ""
	}
	return "servidor=" + url.QueryEscape(name)
}

func offlineMsg(name string) string { return fmt.Sprintf("O servidor %s está fora do ar", name) }
