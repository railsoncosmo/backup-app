// Package auth cuida do hash de senha (PBKDF2-SHA256, só biblioteca padrão)
// dos passes curtos assinados por HMAC, dos códigos de duas etapas e do limite de tentativas.
package auth

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const iterations = 600_000

var b64 = base64.RawURLEncoding

// HashPassword gera "pbkdf2-sha256$<iter>$<salt>$<hash>".
func HashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, iterations, 32)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", iterations, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

func CheckPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < 1 {
		return false
	}
	salt, err1 := b64.DecodeString(parts[2])
	want, err2 := b64.DecodeString(parts[3])
	if err1 != nil || err2 != nil {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iter, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

// Sessão: "<usuario>|<expira_unix>|<hmac>" codificado em base64.
type Sessions struct {
	Secret []byte
	TTL    time.Duration
}

func (s Sessions) Issue(user string) string {
	payload := user + "|" + strconv.FormatInt(time.Now().Add(s.TTL).Unix(), 10)
	return b64.EncodeToString([]byte(payload + "|" + s.sign(payload)))
}

func (s Sessions) Verify(token string) (string, error) {
	raw, err := b64.DecodeString(token)
	if err != nil {
		return "", errors.New("sessão inválida")
	}
	parts := strings.Split(string(raw), "|")
	if len(parts) != 3 {
		return "", errors.New("sessão inválida")
	}
	payload := parts[0] + "|" + parts[1]
	if !hmac.Equal([]byte(parts[2]), []byte(s.sign(payload))) {
		return "", errors.New("sessão inválida")
	}
	exp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return "", errors.New("sessão expirada")
	}
	return parts[0], nil
}

// Expires diz até quando vale uma sessão já verificada (zero se for inválida).
func (s Sessions) Expires(token string) time.Time {
	if _, err := s.Verify(token); err != nil {
		return time.Time{}
	}
	raw, _ := b64.DecodeString(token)
	exp, _ := strconv.ParseInt(strings.Split(string(raw), "|")[1], 10, 64)
	return time.Unix(exp, 0)
}

func (s Sessions) sign(payload string) string {
	m := hmac.New(sha256.New, s.Secret)
	m.Write([]byte(payload))
	return b64.EncodeToString(m.Sum(nil))
}
