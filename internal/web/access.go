package web

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"log"
	"math"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"rsc.io/qr"

	"github.com/railsoncosmo/hub-backup/internal/auth"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

// Acesso ao painel: senha, verificação em duas etapas e sessões. As sessões ficam
// no banco, então "Sair" e "Encerrar" valem de verdade.

const (
	sessionCookie = "bk_session"
	ticketCookie  = "bk_2fa"    // a senha já foi conferida; falta o código
	deviceCookie  = "bk_device" // este navegador já entrou antes
	sessionTTL    = 12 * time.Hour
	ticketTTL     = 5 * time.Minute
	deviceTTL     = 180 * 24 * time.Hour
	recoveryCodes = 10
)

type access struct {
	setup sync.Mutex // primeiro acesso

	byIP   auth.Limiter  // tentativas de um endereço
	all    auth.Rate     // senhas conferidas por minuto, venham de onde vierem
	byUser auth.Limiter  // conferências de código da conta, venham de onde vierem
	hashes chan struct{} // conferir a senha é caro de propósito: poucas por vez

	// Quem já entrou tem contagem e fila próprias: tentativas de estranhos não
	// esgotam as dele (device cookies, da OWASP).
	known       auth.Limiter // por navegador conhecido ou sessão aberta
	knownHashes chan struct{}
}

func newAccess() *access {
	return &access{byIP: auth.Limiter{Max: 5}, all: auth.Rate{Max: 30}, byUser: auth.Limiter{Max: 20}, hashes: make(chan struct{}, 2),
		known: auth.Limiter{Max: 5}, knownHashes: make(chan struct{}, 1)}
}

// ---------- de onde vem o pedido ----------

// viaProxy: a conexão veio de um proxy reverso configurado, então os cabeçalhos dele
// valem. Nem a própria máquina é confiável sozinha: um túnel SSH também chega por ela.
func (s *Server) viaProxy(ip string) bool {
	return ip != "" && s.Cfg != nil && slices.ContainsFunc(s.Cfg.TrustedProxies, func(p string) bool {
		if net, err := netip.ParsePrefix(p); err == nil {
			a, _ := netip.ParseAddr(ip)
			return net.Contains(a)
		}
		return plainIP(p) == ip
	})
}

// clientIP é o endereço de quem acessa. X-Forwarded-For é lido da direita para a
// esquerda: o que o próprio cliente escreveu fica à esquerda e é ignorado.
func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := plainIP(host)
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0 && s.viaProxy(ip); i-- {
		next := plainIP(strings.TrimSpace(hops[i]))
		if next == "" {
			break
		}
		ip = next
	}
	return ip
}

func plainIP(s string) string {
	a, err := netip.ParseAddr(s)
	if err != nil {
		return ""
	}
	return a.Unmap().WithZone("").String()
}

// limitKey junta um bloco IPv6 /64, que costuma ser de um cliente só.
func limitKey(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil || a.Is4() {
		return ip
	}
	p, _ := a.Prefix(64)
	return p.String()
}

func (s *Server) isHTTPS(r *http.Request) bool {
	if r.TLS != nil || s.Cfg != nil && s.Cfg.SecureCookie {
		return true
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return s.viaProxy(plainIP(host)) && r.Header.Get("X-Forwarded-Proto") == "https"
}

// ---------- sessão ----------

type sessionKey struct{}

// password é a senha em vigor: a trocada pelo painel ou, se não houver, a do arquivo
// de configuração. Mudar o arquivo anula a do painel, para recuperar o acesso.
// Se o banco falhar, o hash volta vazio e ninguém entra.
func (s *Server) password() store.Password {
	base := auth.Digest(s.Cfg.Admin.PasswordHash)
	p, err := s.Store.GetPassword(context.Background(), s.Cfg.Admin.User)
	if err != nil {
		log.Printf("ler a senha do painel: %v", err)
		return store.Password{}
	}
	if p.Hash == "" || p.Base != base {
		return store.Password{Hash: s.Cfg.Admin.PasswordHash, Base: base}
	}
	return p
}

func (s *Server) credOf(hash string) string { return auth.Digest(s.Cfg.Admin.User + "|" + hash) }
func (s *Server) cred() string              { return s.credOf(s.password().Hash) }

func (s *Server) session(r *http.Request) (store.Session, error) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return store.Session{}, err
	}
	return s.Store.GetSession(r.Context(), auth.Digest(c.Value), s.cred())
}

func (s *Server) openSession(w http.ResponseWriter, r *http.Request) error {
	token, now := auth.NewToken(), time.Now()
	agent := r.UserAgent()
	err := s.Store.CreateSession(r.Context(), store.Session{Hash: auth.Digest(token), User: s.Cfg.Admin.User, Cred: s.cred(),
		IP: s.clientIP(r), Agent: agent[:min(len(agent), 300)], CreatedAt: now, ExpiresAt: now.Add(sessionTTL)})
	if err != nil {
		return err
	}
	s.setCookie(w, r, sessionCookie, token, "/", sessionTTL)
	return nil
}

func (s *Server) setCookie(w http.ResponseWriter, r *http.Request, name, value, path string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: path, HttpOnly: true, Secure: s.isHTTPS(r),
		SameSite: http.SameSiteStrictMode, MaxAge: int(ttl.Seconds())}) // ttl negativo apaga
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		x, err := s.session(r)
		if err != nil {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		// CSRF: além de SameSite=Strict, POST precisa vir do próprio painel.
		if r.Method == http.MethodPost && !sameOrigin(r) {
			http.Error(w, "origem inválida", http.StatusForbidden)
			return
		}
		if r.URL.Path != setupPath && r.URL.Path != "/logout" && s.password().Temporary {
			http.Redirect(w, r, setupPath, http.StatusSeeOther)
			return
		}
		if time.Since(x.LastSeen) > time.Minute {
			_ = s.Store.TouchSession(r.Context(), x.Hash, s.clientIP(r))
		}
		w.Header().Set("Cache-Control", "no-store") // nada fica no cache do navegador depois de sair
		ctx := context.WithValue(r.Context(), userKey{}, x.User)
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, sessionKey{}, x)))
	})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	x, _ := r.Context().Value(sessionKey{}).(store.Session)
	if err := s.Store.DeleteSession(r.Context(), x.User, x.Hash); err != nil {
		s.fail(w, err)
		return
	}
	s.setCookie(w, r, sessionCookie, "", "/", -time.Second)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// ---------- entrar ----------

type loginData struct {
	Code  bool   // segunda etapa
	First string // primeiro acesso: comando que mostra a senha provisória
	User  string
}

func (s *Server) loginData(code bool) loginData {
	d := loginData{Code: code}
	if !code && s.password().Temporary {
		d.First, d.User = InitialPasswordCommand(s.Cfg, s.SelfName), s.Cfg.Admin.User
	}
	return d
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "login", page{Title: "Entrar", Data: s.loginData(false)})
}

func (s *Server) denyLogin(w http.ResponseWriter, r *http.Request, code bool, status int, msg string) {
	log.Printf("acesso negado (%d) de %s: %s", status, s.clientIP(r), msg)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	s.render(w, r, "login", page{Title: "Entrar", Error: msg, Data: s.loginData(code)})
}

func waitMsg(d time.Duration) string {
	n := int(math.Ceil(d.Minutes()))
	if n <= 1 {
		return "Muitas tentativas. Aguarde 1 minuto e tente de novo."
	}
	return fmt.Sprintf("Muitas tentativas. Aguarde %d minutos e tente de novo.", n)
}

// devices assina o cookie de navegador conhecido. Ele não dá acesso a nada: a senha
// e o código continuam exigidos, com o mesmo limite de tentativas.
func (s *Server) devices() auth.Sessions {
	return auth.Sessions{Secret: []byte("device|" + s.Cfg.SessionSecret), TTL: deviceTTL}
}

// device devolve a identificação do navegador conhecido, ou "". Trocar a senha anula as antigas.
func (s *Server) device(r *http.Request) string {
	c, err := r.Cookie(deviceCookie)
	if err != nil {
		return ""
	}
	v, err := s.devices().Verify(c.Value)
	cred, id, ok := strings.Cut(v, ".")
	if err != nil || !ok || cred != s.cred() {
		return ""
	}
	return id
}

// rememberDevice mantém a identificação que já existir, para entrar várias vezes
// não render várias contagens.
func (s *Server) rememberDevice(w http.ResponseWriter, r *http.Request) {
	id := s.device(r)
	if id == "" {
		id = auth.NewToken()
	}
	s.setCookie(w, r, deviceCookie, s.devices().Issue(s.cred()+"."+id), "/login", deviceTTL)
}

// checkPassword gasta o mesmo tempo com usuário certo ou errado. known usa a fila
// de quem já entrou, para não esperar atrás de estranhos.
func (s *Server) checkPassword(ctx context.Context, pass string, known bool) bool {
	queue := s.access.hashes
	if known {
		queue = s.access.knownHashes
	}
	select {
	case queue <- struct{}{}:
		defer func() { <-queue }()
	case <-ctx.Done():
		return false
	}
	return auth.CheckPassword(s.password().Hash, pass)
}

// loginLimit escolhe a contagem do pedido: a do navegador conhecido ou a do endereço.
func (s *Server) loginLimit(r *http.Request) (l *auth.Limiter, key string, known bool) {
	if id := s.device(r); id != "" {
		return &s.access.known, "device:" + id, true
	}
	return &s.access.byIP, limitKey(s.clientIP(r)), false
}

func (s *Server) loginSubmit(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "origem inválida", http.StatusForbidden)
		return
	}
	limit, key, known := s.loginLimit(r)
	if wait := limit.Take(key); wait > 0 {
		s.denyLogin(w, r, false, http.StatusTooManyRequests, waitMsg(wait))
		return
	}
	if !known && !s.access.all.Take() {
		s.denyLogin(w, r, false, http.StatusTooManyRequests, waitMsg(time.Minute))
		return
	}
	passOK := s.checkPassword(r.Context(), r.PostFormValue("password"), known)
	if r.PostFormValue("user") != s.Cfg.Admin.User || !passOK {
		s.denyLogin(w, r, false, http.StatusUnauthorized, "Usuário ou senha inválidos.")
		return
	}
	tf, err := s.Store.GetTwoFactor(r.Context(), s.Cfg.Admin.User)
	if err != nil {
		s.fail(w, err)
		return
	}
	if tf.Enabled { // a contagem só zera depois do código
		s.setCookie(w, r, ticketCookie, s.tickets().Issue(s.cred()), "/login", ticketTTL)
		http.Redirect(w, r, "/login/code", http.StatusSeeOther)
		return
	}
	limit.Reset(key)
	s.enter(w, r)
}

func (s *Server) enter(w http.ResponseWriter, r *http.Request) {
	if err := s.openSession(w, r); err != nil {
		s.fail(w, err)
		return
	}
	s.rememberDevice(w, r)
	log.Printf("acesso ao painel de %s", s.clientIP(r))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// tickets assina a passagem entre a senha e o código. O segredo é derivado, para
// um valor assinado com outra finalidade não servir aqui.
func (s *Server) tickets() auth.Sessions {
	return auth.Sessions{Secret: []byte("2fa|" + s.Cfg.SessionSecret), TTL: ticketTTL}
}

func (s *Server) hasTicket(r *http.Request) bool {
	c, err := r.Cookie(ticketCookie)
	if err != nil {
		return false
	}
	cred, err := s.tickets().Verify(c.Value)
	return err == nil && cred == s.cred()
}

func (s *Server) loginCodePage(w http.ResponseWriter, r *http.Request) {
	if !s.hasTicket(r) {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	s.render(w, r, "login", page{Title: "Verificação em duas etapas", Data: loginData{Code: true}})
}

func (s *Server) loginCodeSubmit(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "origem inválida", http.StatusForbidden)
		return
	}
	if !s.hasTicket(r) { // passou de 5 minutos
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	limit, key, known := s.loginLimit(r)
	wait := limit.Take(key)
	if wait == 0 && !known {
		wait = s.access.byUser.Take(s.Cfg.Admin.User)
	}
	if wait > 0 {
		s.denyLogin(w, r, true, http.StatusTooManyRequests, waitMsg(wait))
		return
	}
	ok, err := s.checkCode(r.Context(), r.PostFormValue("code"))
	if err != nil {
		s.fail(w, err)
		return
	}
	if !ok {
		s.denyLogin(w, r, true, http.StatusUnauthorized, "Código inválido ou já usado.")
		return
	}
	limit.Reset(key)
	if !known {
		s.access.byUser.Reset(s.Cfg.Admin.User)
	}
	s.setCookie(w, r, ticketCookie, "", "/login", -time.Second)
	s.enter(w, r)
}

// checkCode aceita o código do aplicativo ou um de recuperação e o gasta.
func (s *Server) checkCode(ctx context.Context, code string) (bool, error) {
	user := s.Cfg.Admin.User
	tf, err := s.Store.GetTwoFactor(ctx, user)
	if err != nil {
		return false, err
	}
	code = auth.NormalizeCode(code)
	if len(code) != 6 {
		if !tf.Enabled || code == "" {
			return false, nil
		}
		return s.Store.UseRecoveryCode(ctx, user, auth.Digest(code))
	}
	secret, err := s.Dest.Box.Open(tf.Secret)
	if err != nil {
		return false, err
	}
	step, ok := auth.CheckTOTP(string(secret), code, time.Now())
	if !ok {
		return false, nil
	}
	return s.Store.UseStep(ctx, user, step)
}

// ---------- perfil: duas etapas e sessões ----------

type sessionRow struct {
	store.Session
	Device  string
	Mobile  bool
	Current bool
}

func (s *Server) sessionRows(ctx context.Context, cur store.Session) []sessionRow {
	list, _ := s.Store.ListSessions(ctx, cur.User, cur.Cred)
	var out []sessionRow
	for _, x := range list {
		out = append(out, sessionRow{Session: x, Device: device(x.Agent), Mobile: mobile(x.Agent), Current: x.Hash == cur.Hash})
	}
	return out
}

// device resume o User-Agent: "Chrome no macOS".
func device(ua string) string {
	find := func(def string, pairs ...string) string {
		for i := 0; i < len(pairs); i += 2 {
			if strings.Contains(ua, pairs[i]) {
				return pairs[i+1]
			}
		}
		return def
	}
	// A ordem importa: o Edge e o Chrome também dizem ser Safari.
	browser := find("Navegador", "Edg", "Edge", "OPR/", "Opera", "Firefox/", "Firefox", "Chrome/", "Chrome", "CriOS", "Chrome", "Safari/", "Safari")
	system := find("", "iPhone", "iPhone", "iPad", "iPad", "Android", "Android", "Mac OS X", "macOS", "Windows", "Windows", "Linux", "Linux")
	if system == "" {
		return browser
	}
	return browser + " no " + system
}

func mobile(ua string) bool {
	return strings.Contains(ua, "iPhone") || strings.Contains(ua, "iPad") || strings.Contains(ua, "Android")
}

func (s *Server) sessionRevoke(w http.ResponseWriter, r *http.Request) {
	cur, _ := r.Context().Value(sessionKey{}).(store.Session)
	var err error
	msg := "✔ Sessão encerrada."
	if id := r.PostFormValue("id"); id != "" {
		err = s.Store.DeleteSession(r.Context(), cur.User, id)
	} else {
		err = s.Store.DeleteOtherSessions(r.Context(), cur.User, cur.Hash)
		msg = "✔ As outras sessões foram encerradas."
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	setFlash(w, msg)
	http.Redirect(w, r, "/profile", http.StatusSeeOther)
}

type twoFactorData struct {
	QR     template.URL
	Secret string   // para digitar quando não dá para ler o QR
	Codes  []string // de recuperação, mostrados uma única vez
	Renew  bool     // códigos gerados de novo, com a verificação já ativa
}

// twoFactorStart cria um segredo novo e abre a tela de ativação.
func (s *Server) twoFactorStart(w http.ResponseWriter, r *http.Request) {
	sealed, err := s.Dest.Box.Seal([]byte(auth.NewTOTPSecret()))
	if err == nil {
		err = s.Store.StartTwoFactor(r.Context(), s.Cfg.Admin.User, sealed)
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	http.Redirect(w, r, "/profile/2fa", http.StatusSeeOther)
}

func (s *Server) twoFactorPage(w http.ResponseWriter, r *http.Request) { s.twoFactorForm(w, r, "") }

func (s *Server) twoFactorForm(w http.ResponseWriter, r *http.Request, problem string) {
	tf, err := s.Store.GetTwoFactor(r.Context(), s.Cfg.Admin.User)
	if err != nil {
		s.fail(w, err)
		return
	}
	if tf.Enabled || len(tf.Secret) == 0 {
		http.Redirect(w, r, "/profile", http.StatusSeeOther)
		return
	}
	secret, err := s.Dest.Box.Open(tf.Secret)
	if err != nil {
		s.fail(w, err)
		return
	}
	code, err := qr.Encode(auth.TOTPURL(string(secret), "Hub Backup "+s.Cfg.Host, s.Cfg.Admin.User), qr.M)
	if err != nil {
		s.fail(w, err)
		return
	}
	var groups []string
	for g := range slices.Chunk(secret, 4) {
		groups = append(groups, string(g))
	}
	if problem != "" {
		problem = "⚠ " + problem
	}
	s.render(w, r, "two_factor", page{Title: "Verificação em duas etapas", Flash: problem, Data: twoFactorData{
		QR: template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(code.PNG())), Secret: strings.Join(groups, " ")}})
}

// reauth confere de novo a senha e, se needCode, o código: quem pegar uma sessão aberta não
// consegue mudar a proteção da conta.
func (s *Server) reauth(r *http.Request, needCode bool) (problem string, err error) {
	cur, _ := r.Context().Value(sessionKey{}).(store.Session)
	key := "session:" + cur.Hash // tentativas de quem está fora não impedem trocar a senha
	if wait := s.access.known.Take(key); wait > 0 {
		return waitMsg(wait), nil
	}
	if !s.checkPassword(r.Context(), r.PostFormValue("password"), true) {
		return "Senha atual incorreta.", nil
	}
	if !needCode {
		s.access.known.Reset(key)
		return "", nil
	}
	ok, err := s.checkCode(r.Context(), r.PostFormValue("code"))
	if err != nil {
		return "", err
	}
	if !ok {
		return "Código inválido ou já usado. Espere o próximo aparecer no aplicativo.", nil
	}
	s.access.known.Reset(key)
	return "", nil
}

func newCodes() (codes, hashes []string) {
	codes = auth.NewRecoveryCodes(recoveryCodes)
	for _, c := range codes {
		hashes = append(hashes, auth.Digest(auth.NormalizeCode(c)))
	}
	return codes, hashes
}

func (s *Server) twoFactorEnable(w http.ResponseWriter, r *http.Request) {
	ctx, user := r.Context(), s.Cfg.Admin.User
	tf, err := s.Store.GetTwoFactor(ctx, user)
	if err == nil && (tf.Enabled || len(tf.Secret) == 0) {
		http.Redirect(w, r, "/profile", http.StatusSeeOther)
		return
	}
	var problem string
	if err == nil {
		problem, err = s.reauth(r, true)
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	if problem != "" {
		s.twoFactorForm(w, r, problem)
		return
	}
	codes, hashes := newCodes()
	cur, _ := ctx.Value(sessionKey{}).(store.Session)
	err = errors.Join(s.Store.EnableTwoFactor(ctx, user, hashes), s.Store.DeleteOtherSessions(ctx, user, cur.Hash))
	if err != nil {
		s.fail(w, err)
		return
	}
	log.Printf("verificação em duas etapas ativada de %s", s.clientIP(r))
	s.render(w, r, "two_factor", page{Title: "Códigos de recuperação", Data: twoFactorData{Codes: codes}})
}
