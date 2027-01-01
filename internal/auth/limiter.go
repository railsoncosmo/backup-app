package auth

import (
	"sync"
	"time"
)

// Limiter freia a adivinhação de senhas e códigos: depois de Max tentativas sem
// sucesso, cada nova falha dobra a espera, de 1 minuto até 1 hora.
type Limiter struct {
	Max int

	mu   sync.Mutex
	seen map[string]*attempts
}

type attempts struct {
	count int
	last  time.Time
	until time.Time
}

const (
	limiterForget = 24 * time.Hour // sem novas tentativas, a contagem zera
	limiterKeys   = 50_000         // teto de memória
)

// Take registra uma tentativa e devolve quanto falta esperar (0 = pode tentar).
// Conta antes de conferir a senha, para pedidos em paralelo não escaparem.
func (l *Limiter) Take(key string) time.Duration { return l.take(key, time.Now()) }

func (l *Limiter) take(key string, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seen == nil {
		l.seen = map[string]*attempts{}
	}
	a := l.seen[key]
	if a == nil || now.Sub(a.last) > limiterForget {
		if len(l.seen) >= limiterKeys {
			l.prune(now)
		}
		a = &attempts{}
		l.seen[key] = a
	}
	if wait := a.until.Sub(now); wait > 0 {
		return wait
	}
	a.count++
	a.last = now
	if over := a.count - l.Max; over >= 0 {
		a.until = now.Add(min(time.Minute<<min(over, 6), time.Hour))
	}
	return 0
}

// Rate é um teto geral por minuto, sem olhar de onde vêm as tentativas.
type Rate struct {
	Max   int
	mu    sync.Mutex
	since time.Time
	count int
}

// Take registra uma tentativa; false = passou do teto deste minuto.
func (r *Rate) Take() bool { return r.take(time.Now()) }

func (r *Rate) take(now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if now.Sub(r.since) >= time.Minute {
		r.since, r.count = now, 0
	}
	r.count++
	return r.count <= r.Max
}

// Reset esquece a chave, depois de um acesso correto.
func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.seen, key)
}

// prune abre espaço: tira primeiro quem não está bloqueado.
func (l *Limiter) prune(now time.Time) {
	for k, a := range l.seen {
		if now.After(a.until) {
			delete(l.seen, k)
		}
	}
	for k := range l.seen {
		if len(l.seen) < limiterKeys {
			return
		}
		delete(l.seen, k)
	}
}
