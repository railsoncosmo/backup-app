package web

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/dest"
	"github.com/railsoncosmo/hub-backup/internal/events"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

// ---------- lista ----------

type destRow struct {
	dest.Decoded
	Jobs int
}

type destList struct {
	Rows []destRow
}

func (s *Server) destRows(ctx context.Context) ([]destRow, error) {
	ds, err := s.Dest.List(ctx)
	if err != nil {
		return nil, err
	}
	usage, _ := s.Store.DestinationUsage(ctx)
	rows := make([]destRow, 0, len(ds))
	for _, d := range ds {
		rows = append(rows, destRow{Decoded: d, Jobs: usage[d.ID]})
	}
	return rows, nil
}

// connectionsPage é a única tela das contas de backup: situação, configuração e
// escolha da padrão. No código e no banco, uma conexão se chama destination.
func (s *Server) connectionsPage(w http.ResponseWriter, r *http.Request) {
	rows, err := s.destRows(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, r, "connections", page{Title: "Minhas conexões", Data: destList{Rows: rows}})
}

// ---------- formulário ----------

type destForm struct {
	Dest        dest.Decoded
	IsNew       bool
	Errors      map[string]string
	RedirectURI string // para cadastrar no OAuth client do Google
	HasSecrets  bool   // edição: credenciais já salvas (campos vazios = manter)
	Step        string // passo pedido no endereço

	DefaultLocked bool // já é a padrão (ou será, por ser a única): só se troca ativando outra
}

// wizStep é um passo do assistente de conexão.
type wizStep struct {
	Key, Label string
	Kind       string // só para este tipo de conta; vazio = todos
	Done       bool
}

// Steps lista os passos, na ordem. Ao cadastrar, vêm os de todos os tipos e o
// app.js mostra só os do tipo escolhido.
func (f destForm) Steps() []wizStep {
	all := []wizStep{
		{Key: "conta", Label: "Conta"},
		{Key: "api", Label: "Ativar a API", Kind: store.DestGDrive},
		{Key: "app", Label: "Nome do app", Kind: store.DestGDrive},
		{Key: "publico", Label: "Liberar o acesso", Kind: store.DestGDrive},
		{Key: "cliente", Label: "Credenciais", Kind: store.DestGDrive},
		{Key: "s3-bucket", Label: "Bucket", Kind: store.DestS3},
		{Key: "s3-chaves", Label: "Chaves de acesso", Kind: store.DestS3},
		{Key: "r2-bucket", Label: "Bucket", Kind: store.DestR2},
		{Key: "r2-chaves", Label: "Token de acesso", Kind: store.DestR2},
		{Key: "guarda", Label: "Pasta"},
		{Key: "google", Label: "Conectar com Google", Kind: store.DestGDrive},
		{Key: "testar", Label: "Testar"},
	}
	if f.IsNew {
		return all
	}
	out := all[:0]
	for _, st := range all {
		if st.Kind != "" && st.Kind != f.Dest.Kind {
			continue
		}
		switch st.Key {
		case "google":
			st.Done = f.Dest.Connected()
		case "testar":
			st.Done = f.Dest.Initialized
		default: // já salvo
			st.Done = true
		}
		out = append(out, st)
	}
	return out
}

// Start escolhe o passo em que a tela abre: o do primeiro erro, o pedido no
// endereço (?passo=) ou o próximo que falta.
func (f destForm) Start() string {
	owner := map[string]string{"name": "conta", "kind": "conta", "client": "cliente",
		"bucket": f.Dest.Kind + "-bucket", "region": "s3-bucket", "account_id": "r2-bucket", "keys": f.Dest.Kind + "-chaves",
		"path": "guarda"}
	steps := f.Steps()
	for _, st := range steps {
		for field := range f.Errors {
			if owner[field] == st.Key {
				return st.Key
			}
		}
	}
	if f.IsNew {
		return "conta"
	}
	for _, st := range steps {
		if st.Key == f.Step {
			return st.Key
		}
	}
	if !f.Dest.Connected() {
		return "google"
	}
	return "testar"
}

func (s *Server) destNew(w http.ResponseWriter, r *http.Request) {
	f := destForm{IsNew: true, RedirectURI: s.googleRedirectURI(r), Errors: map[string]string{}}
	f.Dest.Kind = store.DestGDrive
	all, _ := s.Dest.List(r.Context())
	f.DefaultLocked = len(all) == 0
	f.Dest.Settings = dest.Settings{Region: "sa-east-1", Path: "backups"}
	s.render(w, r, "destination_form", page{Title: "Cadastrar conexão", Data: f})
}

func (s *Server) loadDest(w http.ResponseWriter, r *http.Request) (dest.Decoded, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return dest.Decoded{}, false
	}
	d, err := s.Dest.Get(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return d, false
	}
	if err != nil {
		s.fail(w, err)
		return d, false
	}
	return d, true
}

func (s *Server) destEdit(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDest(w, r)
	if !ok {
		return
	}
	f := destForm{Dest: d, RedirectURI: s.googleRedirectURI(r), HasSecrets: true, Errors: map[string]string{}, Step: r.URL.Query().Get("passo"), DefaultLocked: d.IsDefault}
	f.Dest.Secrets = dest.Secrets{Token: d.Secrets.Token} // nada de segredo volta para o navegador
	s.render(w, r, "destination_form", page{Title: "Conexão: " + d.Name, Data: f})
}

func (s *Server) destSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var d dest.Decoded
	isNew := r.PathValue("id") == ""
	if !isNew {
		var ok bool
		if d, ok = s.loadDest(w, r); !ok {
			return
		}
	}
	old := d
	val := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }

	d.Name = val("name")
	if isNew {
		d.Kind = val("kind")
	}
	// O padrão não se desmarca: escolhe-se outro destino como padrão.
	d.IsDefault = old.IsDefault || r.PostFormValue("is_default") == "on"
	d.Settings = dest.Settings{Path: strings.Trim(val("path"), "/")}
	var in dest.Secrets
	switch d.Kind {
	case store.DestS3:
		d.Settings.Bucket, d.Settings.Region = val("s3_bucket"), val("s3_region")
		in.AccessKeyID, in.SecretAccessKey = val("s3_access_key_id"), val("s3_secret_access_key")
	case store.DestR2:
		d.Settings.Bucket, d.Settings.AccountID = val("r2_bucket"), strings.ToLower(val("r2_account_id"))
		in.AccessKeyID, in.SecretAccessKey = val("r2_access_key_id"), val("r2_secret_access_key")
	case store.DestGDrive:
		in.ClientID, in.ClientSecret = val("gd_client_id"), val("gd_client_secret")
	}

	errs := dest.Validate(d.Kind, d.Settings, in, isNew)
	// Dois destinos na mesma pasta misturariam os backups.
	all, _ := s.Dest.List(ctx)
	for _, o := range all {
		if o.ID != d.ID && errs["path"] == "" && dest.Place(o.Kind, o.Settings) == dest.Place(d.Kind, d.Settings) &&
			(d.Kind != store.DestGDrive || o.Secrets.ClientID == keepOld(in.ClientID, old.Secrets.ClientID)) {
			errs["path"] = "Esta pasta já é usada pela conexão " + o.Name + ". Escolha outra."
		}
	}
	if d.Name == "" || len(d.Name) > 80 {
		errs["name"] = "Informe um nome (até 80 caracteres)."
	}

	// Edição: campo de segredo vazio = manter o que está salvo.
	sec := dest.Secrets{
		AccessKeyID:     keepOld(in.AccessKeyID, old.Secrets.AccessKeyID),
		SecretAccessKey: keepOld(in.SecretAccessKey, old.Secrets.SecretAccessKey),
		ClientID:        keepOld(in.ClientID, old.Secrets.ClientID),
		ClientSecret:    keepOld(in.ClientSecret, old.Secrets.ClientSecret),
		Token:           old.Secrets.Token,
		ResticPassword:  old.Secrets.ResticPassword,
		OldPassword:     old.Secrets.OldPassword,
	}
	if d.Kind == store.DestGDrive && sec.ClientID != old.Secrets.ClientID {
		sec.Token = "" // outro OAuth client: precisa conectar de novo
	}
	d.Secrets = sec

	if len(errs) > 0 {
		f := destForm{Dest: d, IsNew: isNew, Errors: errs, RedirectURI: s.googleRedirectURI(r), HasSecrets: !isNew, DefaultLocked: old.IsDefault || len(all) == 0}
		f.Dest.Secrets = dest.Secrets{Token: old.Secrets.Token}
		s.render(w, r, "destination_form", page{Title: "Conexão", Flash: "⚠ Corrija os campos destacados.", Data: f})
		return
	}
	// Outro lugar ou outra conta: o que foi testado não vale mais.
	if !isNew && (dest.Place(d.Kind, d.Settings) != dest.Place(old.Kind, old.Settings) ||
		sec.AccessKeyID != old.Secrets.AccessKeyID || sec.Token != old.Secrets.Token) {
		d.Initialized = false
	}
	if err := s.Dest.Save(ctx, &d); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			f := destForm{Dest: d, IsNew: isNew, Errors: map[string]string{"name": "Já existe uma conexão com esse nome."},
				RedirectURI: s.googleRedirectURI(r), HasSecrets: !isNew, DefaultLocked: old.IsDefault || len(all) == 0}
			f.Dest.Secrets = dest.Secrets{Token: old.Secrets.Token}
			s.render(w, r, "destination_form", page{Title: "Conexão", Flash: "⚠ Corrija os campos destacados.", Data: f})
			return
		}
		s.fail(w, err)
		return
	}
	next := "Conexão salva. Já dá para cadastrar um backup. Se quiser, teste o acesso antes."
	if d.Kind == store.DestGDrive && d.Secrets.Token == "" {
		next = "Conexão salva. Agora clique em \"Conectar com Google\" para autorizar o acesso ao Drive."
	}
	if !d.Initialized {
		setFlash(w, next)
	} else {
		setFlash(w, "Conexão salva.")
	}
	http.Redirect(w, r, fmt.Sprintf("/connections/%d/edit", d.ID), http.StatusSeeOther)
}

func keepOld(newV, oldV string) string {
	if newV == "" {
		return oldV
	}
	return newV
}

// ---------- ações ----------

// destTest confere se dá para gravar, ler e apagar na conta. É opcional.
func (s *Server) destTest(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDest(w, r)
	if !ok {
		return
	}
	noDeadline(w)
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute) // a primeira vez baixa a imagem do rclone
	defer cancel()
	t, _, err := s.Dest.TargetFor(ctx, d.ID)
	if err == nil {
		err = s.Vault.Test(ctx, t)
	}
	_ = s.Store.SetDestinationInitialized(r.Context(), d.ID, err == nil)
	if err != nil {
		text := "⚠ O teste falhou."
		if p := explain(err.Error(), store.Job{}); p.Action != "" {
			text += " " + p.Title + ". " + p.Detail
		}
		setFlash(w, text+"\n"+lastLines(err.Error(), 6))
	} else {
		setFlash(w, "✔ Tudo certo: o painel consegue gravar, ler e apagar nesta pasta.")
	}
	http.Redirect(w, r, fmt.Sprintf("/connections/%d/edit", d.ID), http.StatusSeeOther)
}

func (s *Server) destMakeDefault(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDest(w, r)
	if !ok {
		return
	}
	d.IsDefault = true
	if err := s.Dest.Save(r.Context(), &d); err != nil {
		s.fail(w, err)
		return
	}
	if r.Header.Get("X-Live") != "" { // toggle da página da conexão: a tela já mostra o resultado
		w.WriteHeader(http.StatusNoContent)
		return
	}
	setFlash(w, d.Name+" agora é a conexão padrão. Os jobs que já existem continuam onde estão; para mudar um deles, edite o job.")
	http.Redirect(w, r, "/connections", http.StatusSeeOther)
}

type destDeleteData struct {
	Dest   dest.Decoded
	Jobs   []store.Job    // jobs que usam a conexão
	Others []dest.Decoded // para onde eles podem ir; a padrão vem primeiro
	Busy   bool           // há backup em andamento nela
}

func (s *Server) destDeleteData(ctx context.Context, d dest.Decoded) (destDeleteData, error) {
	out := destDeleteData{Dest: d}
	jobs, err := s.Store.ListJobs(ctx)
	if err != nil {
		return out, err
	}
	for _, j := range jobs {
		if j.DestinationID == d.ID {
			out.Jobs = append(out.Jobs, j)
			out.Busy = out.Busy || s.Runner.IsActive(j.ID)
		}
	}
	all, err := s.Dest.List(ctx)
	for _, o := range all {
		if o.ID != d.ID {
			out.Others = append(out.Others, o)
		}
	}
	return out, err
}

// destDeletePage explica o que será perdido e pergunta o que fazer com os jobs.
// O app.js abre este mesmo conteúdo num modal.
func (s *Server) destDeletePage(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDest(w, r)
	if !ok {
		return
	}
	data, err := s.destDeleteData(r.Context(), d)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, r, "connection_delete", page{Title: "Excluir conexão", Data: data})
}

func (s *Server) destDelete(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDest(w, r)
	if !ok {
		return
	}
	data, err := s.destDeleteData(r.Context(), d)
	if err != nil {
		s.fail(w, err)
		return
	}
	refuse := func(msg string) {
		setFlash(w, "⚠ "+msg)
		http.Redirect(w, r, fmt.Sprintf("/connections/%d/delete", d.ID), http.StatusSeeOther)
	}
	if data.Busy {
		refuse("Há um backup em andamento nesta conexão. Espere terminar.")
		return
	}
	msg := "Conexão " + d.Name + " excluída. Os backups já enviados continuam em " + d.Location() + "."
	var moveTo int64
	if len(data.Jobs) > 0 {
		choice := r.PostFormValue("jobs")
		for _, o := range data.Others {
			if choice == strconv.FormatInt(o.ID, 10) {
				moveTo = o.ID
				msg += " Os jobs dela agora usam " + o.Name + "."
			}
		}
		if moveTo == 0 && choice != "none" {
			refuse("Escolha o que fazer com os jobs desta conexão.")
			return
		}
		if moveTo == 0 {
			msg += " Os jobs dela ficaram sem conexão: edite cada um para voltar a fazer backup."
		}
	}
	if err := s.Store.DeleteDestination(r.Context(), d.ID, moveTo); err != nil {
		refuse(err.Error())
		return
	}
	if d.IsDefault && len(data.Others) > 0 {
		if left, _ := s.Dest.List(r.Context()); len(left) > 0 { // a padrão vem primeiro
			msg += " A conexão padrão agora é " + left[0].Name + "."
		}
	}
	setFlash(w, msg)
	http.Redirect(w, r, "/connections", http.StatusSeeOther)
}

// ---------- Google Drive: OAuth ----------

const oauthCookie = "bk_oauth"

// GoogleRefuses: o Google só aceita voltar para https:// ou para a própria máquina.
func (f destForm) GoogleRefuses() bool {
	u, err := url.Parse(f.RedirectURI)
	if err != nil || u.Scheme == "https" {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return u.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback())
}

func (s *Server) googleRedirectURI(r *http.Request) string {
	scheme := "http"
	if s.isHTTPS(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host + "/oauth/google/callback"
}

func (s *Server) oauthSign(payload string) string {
	m := hmac.New(sha256.New, []byte(s.Cfg.SessionSecret))
	m.Write([]byte("oauth|" + payload))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// googleStart manda o navegador para o consentimento do Google.
func (s *Server) googleStart(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDest(w, r)
	if !ok {
		return
	}
	if d.Kind != store.DestGDrive || d.Secrets.ClientID == "" {
		http.Error(w, "a conexão não é do Google Drive ou está sem Client ID", http.StatusBadRequest)
		return
	}
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	nonce := base64.RawURLEncoding.EncodeToString(b)
	payload := fmt.Sprintf("%d|%s|%d", d.ID, nonce, time.Now().Add(10*time.Minute).Unix())
	// SameSite=Lax: a volta do Google é uma navegação vinda de outro site.
	http.SetCookie(w, &http.Cookie{Name: oauthCookie, Value: base64.RawURLEncoding.EncodeToString([]byte(payload + "|" + s.oauthSign(payload))),
		Path: "/oauth/google/callback", HttpOnly: true, Secure: s.isHTTPS(r), SameSite: http.SameSiteLaxMode, MaxAge: 600})
	http.Redirect(w, r, dest.GoogleAuthURL(d.Secrets.ClientID, s.googleRedirectURI(r), nonce), http.StatusSeeOther)
}

// googleCallback é público (o cookie de sessão é SameSite=Strict e não vem na
// volta do Google), mas só aceita a resposta de um fluxo iniciado no painel:
// o cookie assinado tem de bater com o state.
func (s *Server) googleCallback(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: oauthCookie, Value: "", Path: "/oauth/google/callback", MaxAge: -1})
	destID, err := s.checkOAuthState(r)
	if err != nil {
		oauthDone(w, "/connections", "⚠ Autorização inválida: "+err.Error())
		return
	}
	back := fmt.Sprintf("/connections/%d/edit", destID)
	if e := r.URL.Query().Get("error"); e != "" {
		oauthDone(w, back, "⚠ O Google não autorizou o acesso ("+e+").")
		return
	}
	d, err := s.Dest.Get(r.Context(), destID)
	if err != nil {
		oauthDone(w, "/connections", "⚠ "+err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	tok, err := dest.GoogleExchange(ctx, d.Secrets.ClientID, d.Secrets.ClientSecret, s.googleRedirectURI(r), r.URL.Query().Get("code"))
	if err != nil {
		oauthDone(w, back, "⚠ "+err.Error())
		return
	}
	d.Secrets.Token = tok
	d.Initialized = false
	if err := s.Dest.Save(r.Context(), &d); err != nil {
		oauthDone(w, back, "⚠ "+err.Error())
		return
	}
	s.Runner.Events.Publish(events.Event{Type: events.TypeDest})
	oauthDone(w, back, "✔ Google Drive conectado. Já dá para cadastrar um backup. Se quiser, teste o acesso antes.")
}

func (s *Server) checkOAuthState(r *http.Request) (int64, error) {
	c, err := r.Cookie(oauthCookie)
	if err != nil {
		return 0, errors.New("sessão de autorização expirada; tente de novo")
	}
	raw, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return 0, errors.New("cookie inválido")
	}
	parts := strings.Split(string(raw), "|")
	if len(parts) != 4 {
		return 0, errors.New("cookie inválido")
	}
	payload := strings.Join(parts[:3], "|")
	if !hmac.Equal([]byte(parts[3]), []byte(s.oauthSign(payload))) {
		return 0, errors.New("assinatura inválida")
	}
	exp, _ := strconv.ParseInt(parts[2], 10, 64)
	if time.Now().Unix() > exp {
		return 0, errors.New("sessão de autorização expirada; tente de novo")
	}
	if !hmac.Equal([]byte(parts[1]), []byte(r.URL.Query().Get("state"))) {
		return 0, errors.New("state não confere")
	}
	return strconv.ParseInt(parts[0], 10, 64)
}

// oauthDone grava o aviso e volta ao painel por meta refresh: uma navegação
// iniciada pela nossa própria página, para o cookie de sessão (Strict) ir junto.
func oauthDone(w http.ResponseWriter, to, msg string) {
	setFlash(w, msg)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<!DOCTYPE html><meta charset="utf-8"><meta http-equiv="refresh" content="0;url=%[1]s">`+
		`<title>Voltando ao painel…</title><p>Voltando ao painel… <a href="%[1]s">continuar</a></p>`, template.HTMLEscapeString(to))
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
