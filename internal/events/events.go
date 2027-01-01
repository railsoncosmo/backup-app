// Package events distribui, em memória, os avisos de que algo mudou (execução,
// job, destino, container) para as telas abertas do painel.
//
// Um evento é só um sinal: quem recebe busca o estado atual no servidor. Por
// isso nada precisa ser guardado nem reenviado.
package events

import "sync"

const (
	TypeRun       = "run"       // execução mudou de fase ou de progresso
	TypeLog       = "log"       // nova linha no log de uma execução
	TypeJob       = "job"       // job criado, editado, pausado ou excluído
	TypeDest      = "dest"      // destino criado, editado, preparado ou excluído
	TypeContainer = "container" // container criado, ligado, parado ou removido
	TypeServer    = "server"    // servidor cadastrado, conectado, desconectado ou excluído
)

// Fases de um evento TypeRun.
const (
	PhaseQueued   = "queued"
	PhaseStarted  = "started"
	PhaseProgress = "progress"
	PhaseFinished = "finished"
)

type Event struct {
	Type    string `json:"type"`
	RunID   int64  `json:"run_id,omitempty"`
	Name    string `json:"name,omitempty"`
	Trigger string `json:"trigger,omitempty"`
	Phase   string `json:"phase,omitempty"`
	Status  string `json:"status,omitempty"`
}

// Hub entrega cada evento a todos os inscritos. Um *Hub nil é válido e descarta tudo.
type Hub struct {
	mu   sync.Mutex
	subs map[chan Event]struct{}
}

func NewHub() *Hub { return &Hub{subs: map[chan Event]struct{}{}} }

// Subscribe devolve o canal de eventos e a função que cancela a inscrição.
// O canal é fechado no cancelamento ou se o inscrito não acompanhar o ritmo:
// ele deve se inscrever de novo e buscar o estado atual.
func (h *Hub) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 64)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.drop(ch)
	}
}

// Publish nunca bloqueia: um navegador lento não pode atrasar um backup.
func (h *Hub) Publish(e Event) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- e:
		default:
			h.drop(ch)
		}
	}
}

func (h *Hub) drop(ch chan Event) {
	if _, ok := h.subs[ch]; ok {
		delete(h.subs, ch)
		close(ch)
	}
}
