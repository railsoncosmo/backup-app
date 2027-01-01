package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Session é um acesso aberto ao painel. O banco guarda só o resumo do token:
// quem ler o banco não consegue entrar com ele.
type Session struct {
	Hash      string
	User      string
	Cred      string // resumo da senha usada: trocar a senha encerra a sessão
	IP, Agent string
	CreatedAt time.Time
	LastSeen  time.Time
	ExpiresAt time.Time
}

const accessSchema = `
CREATE TABLE IF NOT EXISTS sessions (
	hash       TEXT PRIMARY KEY,
	user       TEXT NOT NULL,
	cred       TEXT NOT NULL,
	ip         TEXT NOT NULL,
	agent      TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	last_seen  INTEGER NOT NULL,
	expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS two_factor (
	user      TEXT PRIMARY KEY,
	secret    BLOB NOT NULL,
	enabled   INTEGER NOT NULL DEFAULT 0,
	last_step INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS recovery_codes (
	user TEXT NOT NULL REFERENCES two_factor(user) ON DELETE CASCADE,
	hash TEXT NOT NULL,
	PRIMARY KEY (user, hash)
);
CREATE TABLE IF NOT EXISTS passwords (
	user       TEXT PRIMARY KEY,
	hash       TEXT NOT NULL,
	base       TEXT NOT NULL,
	changed_at INTEGER NOT NULL
);`

// CreateSession guarda a sessão e aproveita para apagar as vencidas.
func (s *Store) CreateSession(ctx context.Context, x Session) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, time.Now().Unix()); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions (hash, user, cred, ip, agent, created_at, last_seen, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		x.Hash, x.User, x.Cred, x.IP, x.Agent, x.CreatedAt.Unix(), x.CreatedAt.Unix(), x.ExpiresAt.Unix())
	return err
}

const sessionCols = `hash, user, cred, ip, agent, created_at, last_seen, expires_at`

func scanSession(sc interface{ Scan(...any) error }) (Session, error) {
	var x Session
	var created, seen, expires int64
	err := sc.Scan(&x.Hash, &x.User, &x.Cred, &x.IP, &x.Agent, &created, &seen, &expires)
	x.CreatedAt, x.LastSeen, x.ExpiresAt = time.Unix(created, 0), time.Unix(seen, 0), time.Unix(expires, 0)
	return x, err
}

// GetSession devolve ErrNotFound se a sessão venceu, foi encerrada ou é de outra senha.
func (s *Store) GetSession(ctx context.Context, hash, cred string) (Session, error) {
	x, err := scanSession(s.db.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE hash = ? AND cred = ? AND expires_at > ?`, hash, cred, time.Now().Unix()))
	if errors.Is(err, sql.ErrNoRows) {
		return x, ErrNotFound
	}
	return x, err
}

func (s *Store) TouchSession(ctx context.Context, hash, ip string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET last_seen = ?, ip = ? WHERE hash = ?`, time.Now().Unix(), ip, hash)
	return err
}

func (s *Store) ListSessions(ctx context.Context, user, cred string) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE user = ? AND cred = ? AND expires_at > ? ORDER BY last_seen DESC`, user, cred, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		x, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) DeleteSession(ctx context.Context, user, hash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE user = ? AND hash = ?`, user, hash)
	return err
}

// DeleteOtherSessions encerra todas, menos a informada.
func (s *Store) DeleteOtherSessions(ctx context.Context, user, keep string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE user = ? AND hash <> ?`, user, keep)
	return err
}

// Password é a senha trocada pelo painel. Base é o resumo da senha do arquivo de
// configuração no momento da troca: se o arquivo mudar, é ele que volta a valer.
type Password struct {
	Hash, Base string
	ChangedAt  time.Time
	Temporary  bool // criada pelo painel; só serve para escolher a definitiva
}

// GetPassword devolve o valor zero se a senha nunca foi trocada pelo painel.
func (s *Store) GetPassword(ctx context.Context, user string) (Password, error) {
	var p Password
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT hash, base, changed_at, temporary FROM passwords WHERE user = ?`, user).Scan(&p.Hash, &p.Base, &at, &p.Temporary)
	if errors.Is(err, sql.ErrNoRows) {
		return Password{}, nil
	}
	p.ChangedAt = time.Unix(at, 0)
	return p, err
}

// SetPassword troca a senha, encerra as outras sessões e mantém a informada.
func (s *Store) SetPassword(ctx context.Context, user string, p Password, keep, cred string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO passwords (user, hash, base, changed_at, temporary) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(user) DO UPDATE SET hash = excluded.hash, base = excluded.base, changed_at = excluded.changed_at, temporary = excluded.temporary`,
		user, p.Hash, p.Base, p.ChangedAt.Unix(), p.Temporary); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user = ? AND hash <> ?`, user, keep); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET cred = ? WHERE hash = ?`, cred, keep); err != nil {
		return err
	}
	return tx.Commit()
}

// TwoFactor é a verificação em duas etapas de um usuário. Secret vem criptografado.
type TwoFactor struct {
	Secret  []byte
	Enabled bool
	Codes   int // códigos de recuperação que ainda não foram usados
}

// GetTwoFactor devolve o valor zero se o usuário nunca configurou.
func (s *Store) GetTwoFactor(ctx context.Context, user string) (TwoFactor, error) {
	var t TwoFactor
	err := s.db.QueryRowContext(ctx, `SELECT secret, enabled, (SELECT COUNT(*) FROM recovery_codes c WHERE c.user = t.user) FROM two_factor t WHERE user = ?`, user).
		Scan(&t.Secret, &t.Enabled, &t.Codes)
	if errors.Is(err, sql.ErrNoRows) {
		return TwoFactor{}, nil
	}
	return t, err
}

// StartTwoFactor guarda um segredo novo, ainda sem exigir o código. Não mexe em
// quem já ativou.
func (s *Store) StartTwoFactor(ctx context.Context, user string, secret []byte) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO two_factor (user, secret) VALUES (?, ?)
		ON CONFLICT(user) DO UPDATE SET secret = excluded.secret, last_step = 0 WHERE enabled = 0`, user, secret)
	return err
}

func (s *Store) EnableTwoFactor(ctx context.Context, user string, codeHashes []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE two_factor SET enabled = 1 WHERE user = ?`, user); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user = ?`, user); err != nil {
		return err
	}
	for _, h := range codeHashes {
		if _, err := tx.ExecContext(ctx, `INSERT INTO recovery_codes (user, hash) VALUES (?, ?)`, user, h); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) DisableTwoFactor(ctx context.Context, user string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM two_factor WHERE user = ?`, user)
	return err
}

// UseStep gasta um código do aplicativo; false se ele (ou um mais novo) já foi usado.
func (s *Store) UseStep(ctx context.Context, user string, step int64) (bool, error) {
	return s.changed(s.db.ExecContext(ctx, `UPDATE two_factor SET last_step = ? WHERE user = ? AND last_step < ?`, step, user, step))
}

// UseRecoveryCode gasta um código de recuperação; false se não existe.
func (s *Store) UseRecoveryCode(ctx context.Context, user, hash string) (bool, error) {
	return s.changed(s.db.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user = ? AND hash = ?`, user, hash))
}

func (s *Store) changed(res sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
