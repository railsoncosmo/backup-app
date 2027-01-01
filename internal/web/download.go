package web

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/store"
)

// noDeadline libera a requisição dos limites de tempo do servidor: baixar ou
// preparar pode levar bem mais do que uma página.
func noDeadline(w http.ResponseWriter) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{}) // vencido, ele cancelaria o contexto
	_ = rc.SetWriteDeadline(time.Time{})
}

// runDownload entrega o arquivo de um backup, igual ao que está na conta.
func (s *Server) runDownload(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	run, err := s.Store.GetRun(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	refuse := func(msg string) {
		setFlash(w, "⚠ "+msg)
		http.Redirect(w, r, backTo(r, fmt.Sprintf("/runs/%d", id)), http.StatusSeeOther)
	}
	if run.File != "" && !run.Stored() {
		refuse("Este backup é do formato antigo. O guia docs/restauracao.md explica como abri-lo com o restic.")
		return
	}
	if run.File == "" {
		refuse("Esta execução não gerou nenhum backup para baixar.")
		return
	}
	t, _, err := s.Dest.TargetFor(ctx, run.DestinationID)
	if err != nil {
		refuse("Não foi possível abrir a conexão deste backup. Ela pode ter sido excluída.")
		return
	}
	noDeadline(w)
	f, err := s.Vault.Stat(ctx, t, run.File)
	if err != nil {
		log.Printf("baixar execução %d: %v", id, err)
		msg := "Não foi possível acessar o backup."
		if p := explain(err.Error(), store.Job{}); p.Action != "" {
			msg += " " + p.Title + ". " + p.Detail
		}
		refuse(msg)
		return
	}
	if f == nil {
		refuse("Este backup não está mais guardado: passou do prazo de retenção e foi removido.")
		return
	}

	h := w.Header()
	h.Set("Content-Type", "application/gzip")
	h.Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", downloadName(run)))
	h.Set("Content-Length", strconv.FormatInt(f.Size, 10))           // o navegador mostra o progresso e percebe se vier incompleto
	if token := r.URL.Query().Get("t"); reToken.MatchString(token) { // avisa a página que o download começou
		http.SetCookie(w, &http.Cookie{Name: "bk_download", Value: token, Path: "/", MaxAge: 60, SameSite: http.SameSiteStrictMode})
	}
	out := &countWriter{w: w}
	if err := s.Vault.Read(ctx, t, run.File, out); err != nil {
		if ctx.Err() == nil {
			log.Printf("baixar execução %d: %v", id, err)
		}
		if out.n == 0 && ctx.Err() == nil {
			h.Del("Content-Type")
			h.Del("Content-Disposition")
			h.Del("Content-Length")
			refuse("Não foi possível baixar este backup. Tente de novo em alguns minutos.")
			return
		}
		panic(http.ErrAbortHandler) // corta a conexão: o navegador marca o arquivo como incompleto
	}
}

var reToken = regexp.MustCompile(`^[a-z0-9]{1,24}$`)

// downloadName junta o job e a data: dump-loja_2026-12-24_1800.sql.gz
func downloadName(run store.Run) string {
	return path.Base(path.Dir(run.File)) + "_" + path.Base(run.File)
}

type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}
