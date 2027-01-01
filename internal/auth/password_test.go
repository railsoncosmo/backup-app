package auth

import (
	"testing"
	"time"
)

func TestPassword(t *testing.T) {
	h, err := HashPassword("senha-de-teste-123")
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(h, "senha-de-teste-123") {
		t.Fatal("senha correta rejeitada")
	}
	if CheckPassword(h, "outra") || CheckPassword("lixo", "senha-de-teste-123") {
		t.Fatal("senha errada aceita")
	}
}

func TestSessions(t *testing.T) {
	s := Sessions{Secret: []byte("0123456789abcdef0123456789abcdef"), TTL: time.Hour}
	tok := s.Issue("admin")
	if u, err := s.Verify(tok); err != nil || u != "admin" {
		t.Fatalf("sessão válida rejeitada: %v", err)
	}
	if d := time.Until(s.Expires(tok)); d < 59*time.Minute || d > time.Hour {
		t.Fatalf("validade errada: %v", d)
	}
	if !s.Expires("lixo").IsZero() {
		t.Fatal("sessão inválida com validade")
	}
	other := Sessions{Secret: []byte("outro-segredo-outro-segredo-0000"), TTL: time.Hour}
	if _, err := other.Verify(tok); err == nil {
		t.Fatal("assinatura de outro segredo aceita")
	}
	expired := Sessions{Secret: s.Secret, TTL: -time.Minute}
	if _, err := s.Verify(expired.Issue("admin")); err == nil {
		t.Fatal("sessão expirada aceita")
	}
}
