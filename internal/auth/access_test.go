package auth

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Vetores da RFC 6238 (SHA-1), com os 6 últimos dígitos.
func TestTOTP(t *testing.T) {
	secret := b32.EncodeToString([]byte("12345678901234567890"))
	for at, want := range map[int64]string{59: "287082", 1111111109: "081804", 1111111111: "050471", 1234567890: "005924", 2000000000: "279037", 20000000000: "353130"} {
		if got := TOTPCode(secret, time.Unix(at, 0)); got != want {
			t.Errorf("%d: %s, quero %s", at, got, want)
		}
	}
	now := time.Unix(1234567890, 0)
	for off, want := range map[time.Duration]bool{0: true, -30 * time.Second: true, 30 * time.Second: true, -90 * time.Second: false, 90 * time.Second: false} {
		if _, ok := CheckTOTP(secret, TOTPCode(secret, now.Add(off)), now); ok != want {
			t.Errorf("deslocado %v: %v", off, ok)
		}
	}
	for _, bad := range []string{"", "12345", "abcdef"} {
		if _, ok := CheckTOTP(secret, bad, now); ok {
			t.Errorf("aceitou %q", bad)
		}
	}
	if _, ok := CheckTOTP("", TOTPCode("", now), now); ok {
		t.Error("aceitou segredo vazio")
	}
}

func TestRecoveryCodes(t *testing.T) {
	codes := NewRecoveryCodes(10)
	if len(codes) != 10 || codes[0] == codes[1] || len(NormalizeCode(codes[0])) != 16 {
		t.Fatalf("códigos: %v", codes)
	}
	if NormalizeCode(" "+strings.ToUpper(codes[0])) != NormalizeCode(codes[0]) {
		t.Error("maiúsculas e traços deveriam ser ignorados")
	}
}

func TestLimiter(t *testing.T) {
	l, now := &Limiter{Max: 3}, time.Unix(1_000_000, 0)
	for i := range 3 {
		if w := l.take("a", now); w != 0 {
			t.Fatalf("tentativa %d bloqueada", i)
		}
	}
	if w := l.take("a", now); w != time.Minute {
		t.Errorf("espera = %v", w)
	}
	if w := l.take("b", now); w != 0 {
		t.Error("um endereço bloqueou outro")
	}
	now = now.Add(time.Minute)
	if l.take("a", now) != 0 || l.take("a", now) != 2*time.Minute {
		t.Error("a espera deveria dobrar")
	}
	for range 20 { // nunca passa de 1 hora
		now = now.Add(time.Hour)
		l.take("a", now)
	}
	if w := l.take("a", now); w != time.Hour {
		t.Errorf("teto = %v", w)
	}
	l.Reset("a")
	if l.take("a", now) != 0 {
		t.Error("não zerou depois do acesso")
	}
}

// Pedidos simultâneos não podem furar o limite.
func TestLimiterParallel(t *testing.T) {
	l := &Limiter{Max: 5}
	var ok atomic.Int32
	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() {
			if l.Take("a") == 0 {
				ok.Add(1)
			}
		})
	}
	wg.Wait()
	if ok.Load() != 5 {
		t.Errorf("passaram %d, quero 5", ok.Load())
	}
}
