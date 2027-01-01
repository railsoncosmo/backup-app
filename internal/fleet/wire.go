// Package fleet liga o painel aos outros servidores. Em cada um roda um agente,
// que abre a conexão (WebSocket) para o painel: nenhuma porta precisa ser aberta.
//
// O agente só atende às operações fixas abaixo; não existe "rodar comando". Ele
// nunca recebe a credencial da conta: entrega o arquivo ao painel (ver upload.go).
package fleet

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/railsoncosmo/hub-backup/internal/source"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

const protocol = 3

// Mensagens. Do painel: call, cancel e ack. Do agente: hello, reply, progress,
// log, alert e changed.
type msg struct {
	T       string          `json:"t"`
	ID      string          `json:"id,omitempty"`
	Op      string          `json:"op,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
	Level   string          `json:"level,omitempty"`
	Text    string          `json:"text,omitempty"`
	Err     string          `json:"err,omitempty"`
	Partial bool            `json:"partial,omitempty"` // backup salvo, mas alguns arquivos não puderam ser lidos
}

const (
	opContainers = "containers"
	opInspect    = "inspect"
	opUsage      = "usage"
	opBackup     = "backup"
)

// Info é o que o agente conta sobre a máquina dele.
type Info struct {
	Hostname string `json:"hostname"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Docker   string `json:"docker"`   // versão; vazio = não respondeu
	Isolated bool   `json:"isolated"` // o agente não acessa o Docker: usa o executor
	CanStop  bool   `json:"can_stop"` // pode parar containers durante a cópia
}

// short corta textos longos demais: tudo isto vem do agente e vai para o banco.
func (i Info) short() Info {
	for _, s := range []*string{&i.Hostname, &i.OS, &i.Arch, &i.Docker} {
		*s = strings.ToValidUTF8((*s)[:min(len(*s), 100)], "")
	}
	return i
}

type hello struct {
	Protocol int      `json:"protocol"`
	Info     Info     `json:"info"`
	Tasks    []string `json:"tasks"` // backups em andamento ou com resultado ainda não entregue
}

// work é um backup a fazer. Pass permite enviar um único arquivo.
type work struct {
	Type string        `json:"type"`
	Spec store.JobSpec `json:"spec"`
	Pass string        `json:"pass"`
}

type usageWire struct {
	source.Usage
	Written int64
	Total   int64
}

// EnrollRequest troca o código do comando de instalação por uma identidade.
type EnrollRequest struct {
	Code string `json:"code"`
}

type EnrollReply struct {
	Name  string `json:"name"`
	Token string `json:"token"`
}

var (
	ErrOffline = errors.New("o agente não está conectado")
	errLost    = errors.New("o painel perdeu a conexão com o agente durante o backup")
)

const maxMessage = 8 << 20

func encode(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
