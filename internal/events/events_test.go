package events

import "testing"

func TestPublishEntregaATodos(t *testing.T) {
	h := NewHub()
	a, cancelA := h.Subscribe()
	b, cancelB := h.Subscribe()
	defer cancelA()
	defer cancelB()
	h.Publish(Event{Type: TypeRun, RunID: 7})
	for _, ch := range []<-chan Event{a, b} {
		if e := <-ch; e.RunID != 7 {
			t.Errorf("evento = %+v", e)
		}
	}
}

// Quem não lê é desconectado; Publish não trava e cancelar depois não entra em pânico.
func TestInscritoLentoEDesconectado(t *testing.T) {
	h := NewHub()
	ch, cancel := h.Subscribe()
	for range cap(ch) + 5 {
		h.Publish(Event{Type: TypeLog})
	}
	n := 0
	for range ch {
		n++
	}
	if n != cap(ch) {
		t.Errorf("recebidos = %d, quero %d", n, cap(ch))
	}
	cancel()
}

func TestHubNilDescarta(t *testing.T) {
	var h *Hub
	h.Publish(Event{Type: TypeJob})
}
