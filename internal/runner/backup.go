package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/engine"
	"github.com/railsoncosmo/hub-backup/internal/source"
	"github.com/railsoncosmo/hub-backup/internal/store"
	"github.com/railsoncosmo/hub-backup/internal/vault"
)

// Cada backup é um arquivo: PASTA-DA-CONEXÃO/MÁQUINA/JOB/2026-12-26_1800.sql.gz

const (
	stampMinute = "2006-01-02_1504"
	stampSecond = "2006-01-02_150405"
	unfinished  = ".enviando" // nome provisório, até o arquivo estar completo e conferido
)

// Folder é a pasta de um job dentro da conta.
func (r *Runner) Folder(t vault.Target, job store.Job) string {
	machine := job.Server
	if machine == "" {
		machine = r.Host
	}
	return path.Join(t.Path, machine, job.Folder)
}

func (r *Runner) backup(ctx context.Context, runID int64, job store.Job) store.Run {
	fail := func(format string, a ...any) store.Run {
		return store.Run{Status: store.StatusFailed, Error: fmt.Sprintf(format, a...)}
	}
	target, destName, err := r.Dest.TargetFor(ctx, job.DestinationID)
	if err != nil {
		return fail("%v", err)
	}
	r.logf(runID, "info", "conexão: "+destName)
	dir, ext := r.Folder(target, job), source.Ext(job.Type)
	files, err := r.Vault.List(ctx, target, dir)
	if err != nil {
		return fail("não foi possível acessar a conta: %v", err)
	}
	for _, f := range files { // sobra de uma execução que caiu no meio
		if base, ok := strings.CutSuffix(f.Name, unfinished); ok && !stampOf(base, ext, r.Location).IsZero() {
			_ = r.Vault.Delete(ctx, target, path.Join(dir, f.Name))
		}
	}
	name := newName(time.Now().In(r.Location), ext, files)
	file := path.Join(dir, name)

	received := int64(0)
	out := func(ctx context.Context, rd io.Reader) (err error) {
		received, err = r.Vault.Upload(ctx, target, file+unfinished, rd)
		return err
	}
	hooks := engine.Hooks{
		Progress: func(read int64) { r.progress(runID, read) },
		Log:      func(level, msg string) { r.logf(runID, level, msg) },
		Alert: func(msg string) {
			r.notify(job.Name, runID, msg)
			r.tell(runID, func(ctx context.Context) error { return r.Notifier.Alert(ctx, job.Name, msg) })
		},
	}
	task := engine.Task{Type: job.Type, Spec: job.Spec}
	var sum *engine.Summary
	switch {
	case job.Server == "":
		sum, err = engine.Engine{Docker: r.Docker, Image: r.Vault.Image, Owner: r.Vault.Owner, Journal: r.Journal}.Copy(ctx, task, hooks, out)
	case r.Servers == nil:
		return fail("o servidor %s não está disponível", job.Server)
	default:
		r.logf(runID, "info", "servidor: "+job.Server)
		sum, err = r.Servers.Copy(ctx, job.Server, task, hooks, out)
	}
	partial := errors.Is(err, engine.ErrPartial)
	if err == nil || partial {
		if ctx.Err() != nil {
			err, partial = ctx.Err(), false
		} else if sum == nil || sum.Size != received {
			err, partial = errors.New("o arquivo chegou incompleto à conta"), false
		} else if merr := r.Vault.Move(ctx, target, file+unfinished, file); merr != nil {
			err, partial = merr, false
		}
	}
	if err != nil && !partial {
		if received > 0 {
			dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			_ = r.Vault.Delete(dctx, target, file+unfinished)
			cancel()
		}
		return fail("%v", err)
	}
	if partial {
		r.logf(runID, "aviso", err.Error())
	}
	res := store.Run{Status: store.StatusSuccess, DestinationID: job.DestinationID, File: file, BytesAdded: sum.Size, BytesTotal: sum.Read}
	r.logf(runID, "info", fmt.Sprintf("%s%s: %s, compactado de %s\nsha256 %s", savedMark, file, HumanBytes(sum.Size), HumanBytes(sum.Read), sum.SHA256))

	if was := shrunk(files, ext, name, sum.Size, job.KeepDays, r.Location); was > 0 {
		res.Error = fmt.Sprintf("Este backup ficou bem menor que os anteriores: %s, e já teve %s. Confira se está completo. Os antigos não foram removidos.", HumanBytes(sum.Size), HumanBytes(was))
		r.warn(job.Name, runID, res.Error)
		return res
	}
	keep := job.KeepDays
	if partial { // os completos ficam mais tempo, mas não para sempre
		keep += holdDays
		res.Error = fmt.Sprintf("Alguns arquivos não puderam ser lidos e ficaram fora deste backup. O log mostra quais. Os backups anteriores serão guardados por mais %d dias.", holdDays)
		r.warn(job.Name, runID, res.Error)
	}
	old := expired(files, ext, name, keep, time.Now(), r.Location)
	if len(old) == 0 {
		r.logf(runID, "limpeza", fmt.Sprintf("nenhum backup com mais de %d dias: nada para remover", keep))
		return res
	}
	r.logf(runID, "limpeza", fmt.Sprintf("removendo %d com mais de %d dias:\n%s", len(old), keep, strings.Join(old, "\n")))
	for _, f := range old {
		if err := r.Vault.Delete(ctx, target, path.Join(dir, f)); err != nil {
			res.Status, res.Error = store.StatusFailed, "backup OK, mas a limpeza dos antigos falhou: "+err.Error()
			break
		}
	}
	return res
}

const savedMark = "arquivo guardado: "

// Saved reconhece a linha do log que marca o fim da cópia.
func Saved(l store.LogLine) bool { return l.Level == "info" && strings.HasPrefix(l.Msg, savedMark) }

// newName usa a hora de início; os segundos só entram se já houver um do mesmo minuto.
func newName(now time.Time, ext string, files []vault.File) string {
	name := now.Format(stampMinute) + ext
	for _, f := range files {
		if f.Name == name {
			return now.Format(stampSecond) + ext
		}
	}
	return name
}

var reStamp = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}_\d{4}(\d{2})?$`)

// stampOf lê a data do nome do arquivo; zero se não for um backup nosso deste tipo.
func stampOf(name, ext string, loc *time.Location) time.Time {
	base, ok := strings.CutSuffix(name, ext)
	if !ok || !reStamp.MatchString(base) {
		return time.Time{}
	}
	layout := stampMinute
	if len(base) == len(stampSecond) {
		layout = stampSecond
	}
	t, err := time.ParseInLocation(layout, base, loc)
	if err != nil {
		return time.Time{}
	}
	return t
}

// Backups filtra os arquivos de uma pasta que são backups prontos do job, do mais
// novo para o mais antigo.
func Backups(files []vault.File, job store.Job, loc *time.Location) []Backup {
	var out []Backup
	for i := len(files) - 1; i >= 0; i-- { // o rclone lista por nome, que começa pela data
		if at := stampOf(files[i].Name, source.Ext(job.Type), loc); !at.IsZero() {
			out = append(out, Backup{files[i], at})
		}
	}
	return out
}

type Backup struct {
	vault.File
	At time.Time
}

// holdDays é por quanto tempo, além do prazo, um backup maior segura a limpeza.
const holdDays = 30

// shrunk devolve o tamanho do maior backup recente se o novo tiver menos da metade
// dele; senão, 0. Um banco esvaziado ou um servidor invadido, que mande arquivos
// inúteis todo dia, não pode fazer a limpeza apagar os backups bons.
func shrunk(files []vault.File, ext, current string, size int64, keepDays int, loc *time.Location) int64 {
	newest := stampOf(current, ext, loc)
	limit, biggest := newest.AddDate(0, 0, -keepDays-holdDays), int64(0)
	for _, f := range files {
		if at := stampOf(f.Name, ext, loc); at.After(limit) && !at.After(newest) {
			biggest = max(biggest, f.Size)
		}
	}
	if size < biggest/2 {
		return biggest
	}
	return 0
}

// expired escolhe o que a limpeza remove: só arquivos com nome de backup deste tipo,
// com mais de keepDays dias em relação ao que acabou de ser feito. Se os backups
// pararem por um tempo, os antigos não somem.
func expired(files []vault.File, ext, current string, keepDays int, now time.Time, loc *time.Location) []string {
	newest := stampOf(current, ext, loc)
	if newest.IsZero() || newest.After(now.Add(time.Hour)) {
		return nil
	}
	limit := newest.AddDate(0, 0, -keepDays)
	var out []string
	for _, f := range files {
		if at := stampOf(f.Name, ext, loc); !at.IsZero() && !at.After(limit) && f.Name != current {
			out = append(out, f.Name)
		}
	}
	return out
}
