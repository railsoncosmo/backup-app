package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Server é outra máquina, com um agente. O nome não muda: ele identifica a pasta
// dos backups dela. A máquina do painel não fica aqui; nos jobs, é o nome vazio.
type Server struct {
	Name        string
	Enrolled    bool // já tem um agente com acesso
	CodeExpires time.Time
	Info        string // JSON enviado pelo agente
	CreatedAt   time.Time
	LastSeen    time.Time
}

// O banco guarda só o resumo do token e do código de instalação.
const serverSchema = `
CREATE TABLE IF NOT EXISTS servers (
	name         TEXT PRIMARY KEY,
	token        TEXT NOT NULL DEFAULT '',
	code         TEXT NOT NULL DEFAULT '',
	code_expires INTEGER NOT NULL DEFAULT 0,
	info         TEXT NOT NULL DEFAULT '',
	created_at   INTEGER NOT NULL,
	last_seen    INTEGER NOT NULL DEFAULT 0
);`

const serverCols = `name, token <> '', code_expires, info, created_at, last_seen`

func scanServer(sc interface{ Scan(...any) error }) (Server, error) {
	var x Server
	var expires, created, seen int64
	err := sc.Scan(&x.Name, &x.Enrolled, &expires, &x.Info, &created, &seen)
	if errors.Is(err, sql.ErrNoRows) {
		return x, ErrNotFound
	}
	x.CreatedAt = time.Unix(created, 0)
	if expires > 0 {
		x.CodeExpires = time.Unix(expires, 0)
	}
	if seen > 0 {
		x.LastSeen = time.Unix(seen, 0)
	}
	return x, err
}

func (s *Store) ListServers(ctx context.Context) ([]Server, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+serverCols+` FROM servers ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Server
	for rows.Next() {
		x, err := scanServer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) GetServer(ctx context.Context, name string) (Server, error) {
	return scanServer(s.db.QueryRowContext(ctx, `SELECT `+serverCols+` FROM servers WHERE name = ?`, name))
}

func (s *Store) CreateServer(ctx context.Context, name string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO servers (name, created_at) VALUES (?, ?)`, name, time.Now().Unix())
	return err
}

// SetServerCode troca o código de instalação; o anterior deixa de valer.
func (s *Store) SetServerCode(ctx context.Context, name, code string, expires time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE servers SET code = ?, code_expires = ? WHERE name = ?`, code, expires.Unix(), name)
	return err
}

// EnrollServer gasta o código e registra o token do agente, numa operação só.
func (s *Store) EnrollServer(ctx context.Context, code, token string, now time.Time) (string, error) {
	var name string
	err := s.db.QueryRowContext(ctx, `UPDATE servers SET token = ?, code = '', code_expires = 0
		WHERE code = ? AND code <> '' AND code_expires > ? RETURNING name`, token, code, now.Unix()).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return name, err
}

func (s *Store) ServerByToken(ctx context.Context, token string) (Server, error) {
	return scanServer(s.db.QueryRowContext(ctx, `SELECT `+serverCols+` FROM servers WHERE token = ? AND token <> ''`, token))
}

func (s *Store) TouchServer(ctx context.Context, name, info string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE servers SET last_seen = ?, info = ? WHERE name = ?`, time.Now().Unix(), info, name)
	return err
}

// RevokeServer invalida o token do agente e qualquer código pendente.
func (s *Store) RevokeServer(ctx context.Context, name string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE servers SET token = '', code = '', code_expires = 0 WHERE name = ?`, name)
	return err
}

func (s *Store) DeleteServer(ctx context.Context, name string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM servers WHERE name = ? AND NOT EXISTS (SELECT 1 FROM jobs WHERE server = ?)`, name, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("o servidor %s ainda tem backups configurados", name)
	}
	return nil
}
