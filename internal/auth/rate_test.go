package auth

import (
	"testing"
	"time"
)

func TestRate(t *testing.T) {
	r, now := Rate{Max: 2}, time.Now()
	if !r.take(now) || !r.take(now) || r.take(now.Add(59*time.Second)) {
		t.Error("teto do minuto")
	}
	if !r.take(now.Add(time.Minute)) {
		t.Error("não liberou no minuto seguinte")
	}
}
