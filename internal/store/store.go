// Package store persiste jobs, execuções e logs em SQLite (driver puro Go,
// sem CGO, para manter o binário estático).
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Tipos de job.
const (
	TypeVolume   = "volume"
	TypePostgres = "postgres"
	TypeMySQL    = "mysql"
	TypeMongo    = "mongo"
)

// Status de execução.
const (
	StatusQueued      = "na_fila"
	StatusRunning     = "executando"
	StatusSuccess     = "sucesso"
	StatusFailed      = "falha"
	StatusInterrupted = "interrompido"
)

// Gatilhos.
const (
	TriggerScheduled = "agendado"
	TriggerManual    = "manual"
)

var ErrNotFound = errors.New("não encontrado")

type JobSpec struct {
	Volumes        []string `json:"volumes,omitempty"`         // TypeVolume: volumes Docker
	StopContainers []string `json:"stop_containers,omitempty"` // TypeVolume: parar durante o backup (consistência)
	Container      string   `json:"container,omitempty"`       // bancos: container do SGBD
	DBUser         string   `json:"db_user,omitempty"`         // postgres: usuário (padrão "postgres")
	DBName         string   `json:"db_name,omitempty"`         // vazio = todos os bancos
}

type Job struct {
	ID            int64
	Name          string
	Type          string
	Spec          JobSpec
	CronExpr      string
	Enabled       bool
	KeepDays      int
	DestinationID int64  // para onde vão os backups (0 = nenhum ainda)
	Server        string // onde roda; vazio = a máquina do painel. Não muda depois de criado
	Folder        string // pasta dos arquivos deste job; definida ao criar, não muda com o nome
	CreatedAt     time.Time
	UpdatedAt     time.Time
	MissedAt      time.Time // último horário perdido que já foi avisado
}

// Tipos de destino.
const (
	DestS3     = "s3"
	DestR2     = "r2"
	DestGDrive = "gdrive"
)

// Destination é a conta onde os backups ficam. Settings é JSON sem segredos (bucket,
// região, pasta…); Secrets é JSON criptografado (chaves, token).
type Destination struct {
	ID          int64
	Name        string
	Kind        string
	Settings    string
	Secrets     []byte
	IsDefault   bool
	Initialized bool // já recebeu um backup ou passou no teste
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type Run struct {
	ID         int64
	JobID      sql.NullInt64 // nulo = job excluído
	JobName    string
	Trigger    string
	Status     string
	StartedAt  time.Time
	FinishedAt sql.NullTime
	File       string // caminho do arquivo na conta. Sem barra: código de um backup do formato antigo (restic)
	BytesAdded int64  // tamanho do arquivo compactado
	BytesTotal int64  // tamanho original dos dados
	Error      string

	DestinationID int64  // onde o backup foi guardado; 0 = nenhum
	Server        string // onde rodou; vazio = a máquina do painel
}

func (r Run) Duration() time.Duration {
	if r.FinishedAt.Valid {
		return r.FinishedAt.Time.Sub(r.StartedAt)
	}
	return time.Since(r.StartedAt)
}

// Stored diz se há um arquivo de backup para baixar.
func (r Run) Stored() bool { return strings.Contains(r.File, "/") }

// Warning é algo a conferir num backup que deu certo.
func (r Run) Warning() string {
	if r.Status == StatusSuccess {
		return r.Error
	}
	return ""
}

func (r Run) Active() bool { return r.Status == StatusQueued || r.Status == StatusRunning }

type LogLine struct {
	At    time.Time
	Level string
	Msg   string
}

type Store struct{ db *sql.DB }

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	// Só o dono lê o banco. O SQLite dá aos arquivos auxiliares a permissão do principal.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Chmod(p, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite: uma conexão evita "database is locked"
	s := &Store{db: db}
	return s, s.migrate()
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Ping(ctx context.Context) error {
	var n int
	return s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs`).Scan(&n)
}

func (s *Store) migrate() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS jobs (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	name       TEXT NOT NULL UNIQUE,
	type       TEXT NOT NULL,
	spec       TEXT NOT NULL,
	cron_expr  TEXT NOT NULL,
	enabled    INTEGER NOT NULL DEFAULT 1,
	keep_days  INTEGER NOT NULL DEFAULT 7,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS runs (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	job_id        INTEGER REFERENCES jobs(id) ON DELETE SET NULL,
	job_name      TEXT NOT NULL,
	trigger       TEXT NOT NULL,
	status        TEXT NOT NULL,
	started_at    INTEGER NOT NULL,
	finished_at   INTEGER,
	progress      REAL NOT NULL DEFAULT 0,
	snapshot_id   TEXT NOT NULL DEFAULT '',
	files_new     INTEGER NOT NULL DEFAULT 0,
	files_changed INTEGER NOT NULL DEFAULT 0,
	bytes_added   INTEGER NOT NULL DEFAULT 0,
	bytes_total   INTEGER NOT NULL DEFAULT 0,
	error         TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS runs_job_started ON runs(job_id, started_at DESC);
CREATE TABLE IF NOT EXISTS run_logs (
	run_id INTEGER NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	at     INTEGER NOT NULL,
	level  TEXT NOT NULL,
	msg    TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS run_logs_run ON run_logs(run_id, at);
CREATE TABLE IF NOT EXISTS destinations (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	name        TEXT NOT NULL UNIQUE,
	kind        TEXT NOT NULL,
	settings    TEXT NOT NULL,
	secrets     BLOB,
	is_default  INTEGER NOT NULL DEFAULT 0,
	initialized INTEGER NOT NULL DEFAULT 0,
	created_at  INTEGER NOT NULL,
	updated_at  INTEGER NOT NULL
);
`)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(accessSchema + serverSchema + telegramSchema); err != nil {
		return err
	}
	// Bancos de antes dos servidores: tudo o que existe é da máquina do painel.
	for _, table := range []string{"jobs", "runs"} {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = 'server'`, table).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			if _, err := s.db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN server TEXT NOT NULL DEFAULT ''`); err != nil {
				return err
			}
		}
	}
	// Bancos criados antes dos destinos: acrescenta a coluna nos jobs.
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('jobs') WHERE name = 'destination_id'`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		if _, err = s.db.Exec(`ALTER TABLE jobs ADD COLUMN destination_id INTEGER REFERENCES destinations(id)`); err != nil {
			return err
		}
	}
	// Execuções antigas não diziam para onde foram: vale a conexão atual do job.
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('runs') WHERE name = 'destination_id'`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		if _, err = s.db.Exec(`ALTER TABLE runs ADD COLUMN destination_id INTEGER;
			UPDATE runs SET destination_id = (SELECT destination_id FROM jobs WHERE jobs.id = runs.job_id) WHERE snapshot_id <> ''`); err != nil {
			return err
		}
	}
	// Jobs de antes dos arquivos comuns ainda não têm pasta.
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('jobs') WHERE name = 'folder'`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		if _, err = s.db.Exec(`ALTER TABLE jobs ADD COLUMN folder TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('jobs') WHERE name = 'missed_at'`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		if _, err = s.db.Exec(`ALTER TABLE jobs ADD COLUMN missed_at INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('passwords') WHERE name = 'temporary'`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		if _, err = s.db.Exec(`ALTER TABLE passwords ADD COLUMN temporary INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	ctx := context.Background()
	jobs, err := s.ListJobs(ctx)
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if j.Folder != "" {
			continue
		}
		if j.Folder, err = s.freeFolder(ctx, j.Name, j.Server); err != nil {
			return err
		}
		if _, err := s.db.Exec(`UPDATE jobs SET folder = ? WHERE id = ?`, j.Folder, j.ID); err != nil {
			return err
		}
	}
	return nil
}

// ---------- jobs ----------

const jobCols = `id, name, type, spec, cron_expr, enabled, keep_days, IFNULL(destination_id, 0), created_at, updated_at, server, folder, missed_at`

func scanJob(sc interface{ Scan(...any) error }) (Job, error) {
	var j Job
	var spec string
	var enabled int
	var created, updated, missed int64
	if err := sc.Scan(&j.ID, &j.Name, &j.Type, &spec, &j.CronExpr, &enabled, &j.KeepDays, &j.DestinationID, &created, &updated, &j.Server, &j.Folder, &missed); err != nil {
		return j, err
	}
	j.Enabled = enabled == 1
	j.CreatedAt, j.UpdatedAt, j.MissedAt = time.Unix(created, 0), time.Unix(updated, 0), time.Unix(missed, 0)
	return j, json.Unmarshal([]byte(spec), &j.Spec)
}

func (s *Store) ListJobs(ctx context.Context) ([]Job, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+jobCols+` FROM jobs ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *Store) GetJob(ctx context.Context, id int64) (Job, error) {
	j, err := scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobCols+` FROM jobs WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return j, ErrNotFound
	}
	return j, err
}

func (s *Store) SaveJob(ctx context.Context, j *Job) error {
	spec, err := json.Marshal(j.Spec)
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	if j.ID == 0 {
		if j.Folder, err = s.freeFolder(ctx, j.Name, j.Server); err != nil {
			return err
		}
		res, err := s.db.ExecContext(ctx,
			`INSERT INTO jobs (name, type, spec, cron_expr, enabled, keep_days, destination_id, created_at, updated_at, server, folder) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
			j.Name, j.Type, string(spec), j.CronExpr, boolInt(j.Enabled), j.KeepDays, nullID(j.DestinationID), now, now, j.Server, j.Folder)
		if err != nil {
			return err
		}
		j.ID, err = res.LastInsertId()
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`UPDATE jobs SET name=?, type=?, spec=?, cron_expr=?, enabled=?, keep_days=?, destination_id=?, updated_at=? WHERE id=?`,
		j.Name, j.Type, string(spec), j.CronExpr, boolInt(j.Enabled), j.KeepDays, nullID(j.DestinationID), now, j.ID)
	return err
}

func (s *Store) SetJobEnabled(ctx context.Context, id int64, enabled bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET enabled=?, updated_at=? WHERE id=?`, boolInt(enabled), time.Now().Unix(), id)
	return err
}

// SetJobMissed guarda o horário perdido já avisado, para não avisar duas vezes.
func (s *Store) SetJobMissed(ctx context.Context, id int64, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET missed_at=? WHERE id=?`, at.Unix(), id)
	return err
}

func (s *Store) DeleteJob(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM jobs WHERE id=?`, id)
	return err
}

// ---------- runs ----------

const runCols = `id, job_id, job_name, trigger, status, started_at, finished_at, snapshot_id, bytes_added, bytes_total, error, IFNULL(destination_id, 0), server`

func scanRun(sc interface{ Scan(...any) error }) (Run, error) {
	var r Run
	var started int64
	var finished sql.NullInt64
	err := sc.Scan(&r.ID, &r.JobID, &r.JobName, &r.Trigger, &r.Status, &started, &finished,
		&r.File, &r.BytesAdded, &r.BytesTotal, &r.Error, &r.DestinationID, &r.Server)
	r.StartedAt = time.Unix(started, 0)
	if finished.Valid {
		r.FinishedAt = sql.NullTime{Time: time.Unix(finished.Int64, 0), Valid: true}
	}
	return r, err
}

// CreateRun registra uma execução na fila.
func (s *Store) CreateRun(ctx context.Context, jobID int64, jobName, trigger string) (int64, error) {
	var jid any
	if jobID > 0 {
		jid = jobID
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO runs (job_id, job_name, trigger, status, started_at, server)
			VALUES (?,?,?,?,?, IFNULL((SELECT server FROM jobs WHERE id = ?), ''))`,
		jid, jobName, trigger, StatusQueued, time.Now().Unix(), jid)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) MarkRunning(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE runs SET status=?, started_at=? WHERE id=?`, StatusRunning, time.Now().Unix(), id)
	return err
}

func (s *Store) FinishRun(ctx context.Context, r Run) error {
	_, err := s.db.ExecContext(ctx, `UPDATE runs SET status=?, finished_at=?, snapshot_id=?, bytes_added=?, bytes_total=?, error=?, destination_id=NULLIF(?, 0) WHERE id=?`,
		r.Status, time.Now().Unix(), r.File, r.BytesAdded, r.BytesTotal, r.Error, r.DestinationID, r.ID)
	return err
}

const interruptedMsg = "o painel parou no meio da execução"

// MarkInterrupted fecha execuções que ficaram abertas (serviço caiu/reiniciou) e as devolve.
func (s *Store) MarkInterrupted(ctx context.Context) ([]Run, error) {
	runs, err := s.queryRuns(ctx, `WHERE status IN (?,?) ORDER BY id`, StatusQueued, StatusRunning)
	if err != nil || len(runs) == 0 {
		return nil, err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE runs SET status=?, finished_at=?, error=? WHERE status IN (?,?)`,
		StatusInterrupted, time.Now().Unix(), interruptedMsg, StatusQueued, StatusRunning)
	for i := range runs {
		runs[i].Status, runs[i].Error = StatusInterrupted, interruptedMsg
	}
	return runs, err
}

func (s *Store) GetRun(ctx context.Context, id int64) (Run, error) {
	r, err := scanRun(s.db.QueryRowContext(ctx, `SELECT `+runCols+` FROM runs WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// ListRuns lista as execuções mais recentes; jobID = 0 lista todas.
func (s *Store) ListRuns(ctx context.Context, jobID int64, limit int) ([]Run, error) {
	if jobID > 0 {
		return s.queryRuns(ctx, `WHERE job_id = ? ORDER BY id DESC LIMIT ?`, jobID, limit)
	}
	return s.queryRuns(ctx, `ORDER BY id DESC LIMIT ?`, limit)
}

// RunFilter escolhe execuções do histórico; campos vazios não filtram.
type RunFilter struct {
	JobID  int64
	Status string
	Since  time.Time
}

func (f RunFilter) where() (string, []any) {
	q, args := `WHERE 1=1`, []any{}
	if f.JobID != 0 {
		q, args = q+` AND job_id = ?`, append(args, f.JobID)
	}
	if f.Status != "" {
		q, args = q+` AND status = ?`, append(args, f.Status)
	}
	if !f.Since.IsZero() {
		q, args = q+` AND started_at >= ?`, append(args, f.Since.Unix())
	}
	return q, args
}

// FindRuns devolve uma página do histórico, da execução mais nova para a mais antiga.
func (s *Store) FindRuns(ctx context.Context, f RunFilter, limit, offset int) ([]Run, error) {
	q, args := f.where()
	return s.queryRuns(ctx, q+` ORDER BY id DESC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
}

// CountRuns conta as execuções do filtro por status.
func (s *Store) CountRuns(ctx context.Context, f RunFilter) (map[string]int, error) {
	q, args := f.where()
	rows, err := s.db.QueryContext(ctx, `SELECT status, COUNT(*) FROM runs `+q+` GROUP BY status`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		out[st] = n
	}
	return out, rows.Err()
}

// ListRunsSince lista tudo o que começou a partir de since, do mais novo ao mais antigo.
func (s *Store) ListRunsSince(ctx context.Context, since time.Time) ([]Run, error) {
	return s.queryRuns(ctx, `WHERE started_at >= ? ORDER BY id DESC`, since.Unix())
}

func (s *Store) queryRuns(ctx context.Context, where string, args ...any) ([]Run, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+runCols+` FROM runs `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// LastRuns devolve a execução mais recente de cada job.
func (s *Store) LastRuns(ctx context.Context) (map[int64]Run, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+runCols+` FROM runs
		WHERE id IN (SELECT MAX(id) FROM runs WHERE job_id IS NOT NULL GROUP BY job_id)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out[r.JobID.Int64] = r
	}
	return out, rows.Err()
}

// PruneLogs apaga os logs de execuções com mais de N dias. As execuções ficam:
// ocupam pouco, e o histórico mostra todas.
func (s *Store) PruneLogs(ctx context.Context, olderThan time.Duration) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM run_logs WHERE run_id IN
		(SELECT id FROM runs WHERE started_at < ? AND status NOT IN (?,?))`,
		time.Now().Add(-olderThan).Unix(), StatusQueued, StatusRunning)
	return err
}

// ---------- logs ----------

func (s *Store) AddLog(ctx context.Context, runID int64, level, msg string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO run_logs (run_id, at, level, msg) VALUES (?,?,?,?)`,
		runID, time.Now().Unix(), level, msg)
	return err
}

func (s *Store) ListLogs(ctx context.Context, runID int64) ([]LogLine, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT at, level, msg FROM run_logs WHERE run_id=? ORDER BY rowid`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LogLine
	for rows.Next() {
		var l LogLine
		var at int64
		if err := rows.Scan(&at, &l.Level, &l.Msg); err != nil {
			return nil, err
		}
		l.At = time.Unix(at, 0)
		out = append(out, l)
	}
	return out, rows.Err()
}

// ---------- destinos ----------

const destCols = `id, name, kind, settings, secrets, is_default, initialized, created_at, updated_at`

func scanDest(sc interface{ Scan(...any) error }) (Destination, error) {
	var d Destination
	var def, ini int
	var created, updated int64
	err := sc.Scan(&d.ID, &d.Name, &d.Kind, &d.Settings, &d.Secrets, &def, &ini, &created, &updated)
	d.IsDefault, d.Initialized = def == 1, ini == 1
	d.CreatedAt, d.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
	return d, err
}

func (s *Store) ListDestinations(ctx context.Context) ([]Destination, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+destCols+` FROM destinations ORDER BY is_default DESC, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Destination
	for rows.Next() {
		d, err := scanDest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) GetDestination(ctx context.Context, id int64) (Destination, error) {
	d, err := scanDest(s.db.QueryRowContext(ctx, `SELECT `+destCols+` FROM destinations WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

// SaveDestination cria ou atualiza. O primeiro destino cadastrado vira o padrão.
func (s *Store) SaveDestination(ctx context.Context, d *Destination) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM destinations WHERE id <> ?`, d.ID).Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		d.IsDefault = true
	}
	if d.IsDefault {
		if _, err := tx.ExecContext(ctx, `UPDATE destinations SET is_default=0`); err != nil {
			return err
		}
	}
	if d.ID == 0 {
		res, err := tx.ExecContext(ctx, `INSERT INTO destinations (name, kind, settings, secrets, is_default, initialized, created_at, updated_at)
			VALUES (?,?,?,?,?,?,?,?)`, d.Name, d.Kind, d.Settings, d.Secrets, boolInt(d.IsDefault), boolInt(d.Initialized), now, now)
		if err != nil {
			return err
		}
		if d.ID, err = res.LastInsertId(); err != nil {
			return err
		}
	} else if _, err := tx.ExecContext(ctx, `UPDATE destinations SET name=?, kind=?, settings=?, secrets=?, is_default=?, initialized=?, updated_at=?
		WHERE id=?`, d.Name, d.Kind, d.Settings, d.Secrets, boolInt(d.IsDefault), boolInt(d.Initialized), now, d.ID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) SetDestinationInitialized(ctx context.Context, id int64, ok bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE destinations SET initialized=?, updated_at=? WHERE id=?`, boolInt(ok), time.Now().Unix(), id)
	return err
}

// DeleteDestination apaga o destino. Os jobs que o usavam passam para moveTo
// (0 = ficam sem destino). O padrão passa para outro, se houver.
func (s *Store) DeleteDestination(ctx context.Context, id, moveTo int64) error {
	if id == moveTo {
		return errors.New("escolha outra conexão para os jobs")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE jobs SET destination_id=?, updated_at=? WHERE destination_id=?`, nullID(moveTo), time.Now().Unix(), id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM destinations WHERE id=?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE destinations SET is_default=1
		WHERE id = (SELECT MIN(id) FROM destinations) AND NOT EXISTS (SELECT 1 FROM destinations WHERE is_default=1)`); err != nil {
		return err
	}
	return tx.Commit()
}

// DestinationUsage conta quantos jobs usam cada destino.
func (s *Store) DestinationUsage(ctx context.Context) (map[int64]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT destination_id, COUNT(*) FROM jobs WHERE destination_id IS NOT NULL GROUP BY destination_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
