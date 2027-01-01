package fleet

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"log"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/auth"
	"github.com/railsoncosmo/hub-backup/internal/engine"
)

// Os backups dos outros servidores passam por aqui: o agente envia um arquivo ao
// painel, que o grava na conta. A credencial nunca sai do painel, e um servidor
// invadido não lê, não apaga e não escolhe o nome de nenhum backup.

// UploadPath é onde o painel recebe os arquivos.
const UploadPath = "/agent/upload"

// upload é um envio esperado. O passe dele vale uma vez, até o backup terminar.
type upload struct {
	server string
	sink   engine.Sink
	ctx    context.Context
	cancel context.CancelFunc
	cut    chan struct{} // fechado se o acesso do servidor for revogado

	used bool          // protegido por Hub.mu
	done chan struct{} // fechado ao fim do envio; depois disso, valem os campos abaixo
	size int64
	sum  string
	err  error
	ours bool // a falha foi do lado do painel, não do agente
}

// expect prepara o recebimento e devolve o passe, que vale até end.
func (h *Hub) expect(ctx context.Context, server string, sink engine.Sink) (pass string, u *upload, end func()) {
	pass = auth.NewToken()
	u = &upload{server: server, sink: sink, cut: make(chan struct{}), done: make(chan struct{})}
	u.ctx, u.cancel = context.WithCancel(ctx)
	key := auth.Digest(pass)
	h.mu.Lock()
	h.uploads[key] = u
	h.mu.Unlock()
	return pass, u, func() {
		h.mu.Lock()
		delete(h.uploads, key)
		used := u.used
		h.mu.Unlock()
		u.cancel()
		if used { // espera o que chegou pela metade ser descartado
			select {
			case <-u.done:
			case <-time.After(90 * time.Second):
			}
		}
	}
}

// closeUploads corta na hora o acesso de um servidor revogado.
func (h *Hub) closeUploads(server string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for key, u := range h.uploads {
		if u.server == server {
			delete(h.uploads, key)
			close(u.cut)
			u.cancel()
		}
	}
}

// ServeUpload recebe o arquivo de um backup.
func (h *Hub) ServeUpload(w http.ResponseWriter, r *http.Request) {
	pass, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	h.mu.Lock()
	u := h.uploads[auth.Digest(pass)]
	ok := u != nil && !u.used
	if ok {
		u.used = true
	}
	h.mu.Unlock()
	if !ok {
		http.Error(w, "acesso negado", http.StatusUnauthorized)
		return
	}
	defer close(u.done)

	rc := http.NewResponseController(w) // um envio leva bem mais que uma página
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer context.AfterFunc(u.ctx, cancel)()

	m := &meter{r: r.Body, hash: sha256.New(), max: h.MaxUpload}
	err := u.sink(ctx, m)
	if err != nil {
		_ = rc.SetReadDeadline(time.Now()) // solta quem ainda estiver lendo
		w.Header().Set("Connection", "close")
		u.err, u.ours = err, !m.broken.Load()
		if ctx.Err() == nil {
			log.Printf("recebendo backup de %s: %v", u.server, err)
		}
		// Sem o motivo: ele traz o endereço da conta, que o servidor não precisa saber.
		http.Error(w, "não foi possível guardar o arquivo; veja o motivo no painel", http.StatusBadGateway)
		return
	}
	u.size, u.sum = m.n, hex.EncodeToString(m.hash.Sum(nil))
}

// refused devolve o motivo quando foi o painel que não conseguiu guardar o arquivo.
func (u *upload) refused() error {
	select {
	case <-u.done:
		if u.ours {
			return u.err
		}
	default:
	}
	return nil
}

var errTooBig = errors.New("o backup passou do tamanho máximo aceito de outros servidores (max_upload_gb, na configuração do painel)")

// check compara o que o agente diz ter enviado com o que chegou.
func (u *upload) check(sum *engine.Summary) (*engine.Summary, error) {
	select {
	case <-u.done:
	default:
		return nil, errors.New("o servidor não enviou o arquivo do backup")
	}
	if u.err != nil {
		return nil, u.err
	}
	if sum == nil || sum.Size != u.size || sum.SHA256 != u.sum {
		return nil, errors.New("o arquivo chegou diferente do que o servidor enviou")
	}
	return &engine.Summary{Read: max(sum.Read, 0), Size: u.size, SHA256: u.sum}, nil
}

type meter struct {
	r      io.Reader
	n      int64
	hash   hash.Hash
	max    int64       // 0 = sem limite
	broken atomic.Bool // o agente parou de enviar no meio
}

func (m *meter) Read(p []byte) (int, error) {
	n, err := m.r.Read(p)
	m.n += int64(n)
	m.hash.Write(p[:n])
	if m.max > 0 && m.n > m.max {
		return 0, errTooBig
	}
	if err != nil && err != io.EOF {
		m.broken.Store(true)
	}
	return n, err
}

var uploadClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// sender entrega o arquivo ao painel em que este servidor foi cadastrado.
func (a *Agent) sender(pass string) engine.Sink {
	return func(ctx context.Context, r io.Reader) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.Panel+UploadPath, io.NopCloser(r))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+pass)
		req.Header.Set("Content-Type", "application/octet-stream")
		resp, err := uploadClient.Do(req)
		if err != nil {
			return fmt.Errorf("enviando ao painel: %w", err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("o painel não guardou o arquivo (%d): %s", resp.StatusCode, strings.TrimSpace(string(b)))
		}
		return nil
	}
}
