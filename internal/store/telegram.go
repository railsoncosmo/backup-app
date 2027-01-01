package store

import (
	"context"
	"database/sql"
	"errors"
)

// Telegram é para onde vão os avisos dos backups e o texto de cada um.
type Telegram struct {
	Token     []byte // do bot, criptografado
	Bot       string // nome de usuário do bot, sem @
	ChatID    string // vazio = falta conectar a conversa
	ChatName  string
	OnSuccess bool
	OnFailure bool
	Success   string // modelos das mensagens
	Failure   string
	LastError string // por que o último aviso não chegou; vazio = chegou
}

const telegramSchema = `
CREATE TABLE IF NOT EXISTS telegram (
	id         INTEGER PRIMARY KEY CHECK (id = 1),
	token      BLOB NOT NULL,
	bot        TEXT NOT NULL,
	chat_id    TEXT NOT NULL,
	chat_name  TEXT NOT NULL,
	on_success INTEGER NOT NULL,
	on_failure INTEGER NOT NULL,
	success    TEXT NOT NULL,
	failure    TEXT NOT NULL,
	last_error TEXT NOT NULL
);`

// GetTelegram devolve o valor zero se nada foi configurado.
func (s *Store) GetTelegram(ctx context.Context) (Telegram, error) {
	var t Telegram
	err := s.db.QueryRowContext(ctx, `SELECT token, bot, chat_id, chat_name, on_success, on_failure, success, failure, last_error FROM telegram`).
		Scan(&t.Token, &t.Bot, &t.ChatID, &t.ChatName, &t.OnSuccess, &t.OnFailure, &t.Success, &t.Failure, &t.LastError)
	if errors.Is(err, sql.ErrNoRows) {
		return Telegram{}, nil
	}
	return t, err
}

func (s *Store) SaveTelegram(ctx context.Context, t Telegram) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO telegram (id, token, bot, chat_id, chat_name, on_success, on_failure, success, failure, last_error)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, t.Token, t.Bot, t.ChatID, t.ChatName, t.OnSuccess, t.OnFailure, t.Success, t.Failure, t.LastError)
	return err
}

func (s *Store) SetTelegramError(ctx context.Context, msg string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE telegram SET last_error = ?`, msg)
	return err
}

func (s *Store) DeleteTelegram(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM telegram`)
	return err
}
