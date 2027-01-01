package web

import (
	"fmt"
	"strings"

	"github.com/railsoncosmo/hub-backup/internal/fleet"
	"github.com/railsoncosmo/hub-backup/internal/runner"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

// problem traduz um erro técnico: o que houve, como resolver e onde.
type problem struct {
	Title  string
	Detail string
	Action string // texto do botão; vazio = não há tela que resolva
	URL    string
}

// explain reconhece as falhas mais comuns do rclone e do Docker.
// O texto original continua disponível na página da execução. job pode vir
// vazio (job excluído).
func explain(raw string, job store.Job) *problem {
	if raw == "" {
		return nil
	}
	low := strings.ToLower(raw)
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(low, s) {
				return true
			}
		}
		return false
	}
	p := &problem{}
	toDest := func(action string) {
		p.Action, p.URL = action, "/connections"
		if job.DestinationID != 0 {
			p.URL = fmt.Sprintf("/connections/%d/edit", job.DestinationID)
		}
	}
	container := job.Spec.Container
	if container == "" {
		container = "de origem"
	}

	switch {
	case has(fleet.ErrOffline.Error(), "perdeu a conexão com o agente"):
		p.Title = "O servidor não estava conectado ao painel"
		p.Detail = "Veja se ele está ligado e com internet, e tente de novo."
		if job.Server != "" {
			p.Title = offlineMsg(job.Server)
			if !has(fleet.ErrOffline.Error()) {
				p.Title = "O servidor " + job.Server + " perdeu a conexão durante o backup"
			}
			p.Action, p.URL = "Ver servidor", "/servers/"+job.Server
		}
	case has("cancelado por você"):
		p.Title = "Você cancelou esta execução"
		p.Detail = "Nenhum backup novo foi salvo. Os anteriores continuam guardados."
	case has("a retenção falhou", "a limpeza dos antigos falhou"):
		p.Title = "O backup foi salvo, mas a limpeza dos antigos falhou"
		p.Detail = "Os dados novos estão guardados. Os backups antigos serão removidos na próxima execução que der certo."
	case has("google drive ainda não conectado"):
		p.Title = "O Google Drive não está conectado"
		p.Detail = "Autorize o acesso com a conta Google que vai guardar os backups."
		toDest("Conectar o Google Drive")
	case has("invalid_grant", "token has been expired or revoked"):
		p.Title = "A autorização do Google venceu ou foi revogada"
		p.Detail = "Conecte o Google Drive de novo. Se isso se repete a cada 7 dias, publique o app no Google Cloud (status Em produção)."
		toDest("Reconectar o Google Drive")
	case has("storagequotaexceeded", "storage quota"):
		p.Title = "O Google Drive está sem espaço"
		p.Detail = "Libere espaço na conta ou diminua por quantos dias os backups são guardados."
	case has("job sem conexão", "job sem destino", "destino sem", "conexão sem"):
		p.Title = "O job está sem uma conexão válida"
		p.Detail = "Edite o job e escolha para onde enviar o backup."
		if job.ID != 0 {
			p.Action, p.URL = "Editar job", fmt.Sprintf("/jobs/%d/edit", job.ID)
		}
	case has("invalidaccesskeyid", "signaturedoesnotmatch", "accessdenied", "access denied"):
		p.Title = "O provedor recusou as credenciais"
		p.Detail = "Confira as chaves de acesso e se elas têm permissão de leitura e gravação nesta pasta."
		toDest("Revisar credenciais")
	case has("301 moved permanently", "permanentredirect", "authorizationheadermalformed"):
		p.Title = "O bucket está em outra região"
		p.Detail = "Confira no provedor a região do bucket e corrija na conexão."
		toDest("Corrigir conexão")
	case has("nosuchbucket", "bucket does not exist"):
		p.Title = "O bucket não existe"
		p.Detail = "Confira o nome do bucket na conexão ou crie um com esse nome no provedor."
		toDest("Corrigir conexão")
	case has("short read"):
		p.Title = "Um arquivo mudou durante a cópia"
		p.Detail = "Isso acontece com arquivos em uso. Edite o job e informe o container a parar durante o backup."
		if job.ID != 0 {
			p.Action, p.URL = "Editar job", fmt.Sprintf("/jobs/%d/edit", job.ID)
		}
	case has("no space left on device"):
		p.Title = "O servidor do backup está sem espaço em disco"
		p.Detail = "Libere espaço e tente de novo."
	case has("(413)", "request entity too large"):
		p.Title = "O proxy do painel recusou o tamanho do arquivo"
		p.Detail = "Libere envios grandes para /agent/ no proxy. No Nginx, use client_max_body_size 0."
	case has("cannot connect to the docker daemon", "is the docker daemon running"):
		p.Title = "O Docker não está respondendo"
		p.Detail = "Inicie o Docker no servidor do backup e tente de novo."
	case has("is not running"):
		p.Title = "O container " + container + " está parado"
		p.Detail = "O backup de um banco só funciona com o container ligado. Ligue-o e tente de novo."
		p.Action, p.URL = "Ver containers", "/containers"
		if q := serverQuery(job.Server); q != "" {
			p.URL += "?" + q
		}
	case has("no such container"):
		p.Title = "O container " + container + " não existe mais"
		p.Detail = "Ele foi removido ou renomeado. Edite o job com o nome atual."
		if job.ID != 0 {
			p.Action, p.URL = "Editar job", fmt.Sprintf("/jobs/%d/edit", job.ID)
		}
	case has("password authentication failed", "access denied for user", "authentication failed"):
		p.Title = "O banco recusou o usuário ou a senha"
		p.Detail = "Confira o usuário no job. A senha vem das variáveis do próprio container."
		if job.ID != 0 {
			p.Action, p.URL = "Editar job", fmt.Sprintf("/jobs/%d/edit", job.ID)
		}
	case has("deadline exceeded", "signal: killed"):
		p.Title = "A execução passou do tempo limite"
		p.Detail = "Verifique a internet deste servidor. Para backups grandes, aumente max_run_minutes no arquivo de configuração."
	case has("serviço desligado"):
		p.Title = "O painel foi desligado antes de esta execução começar"
		p.Detail = "Nada foi copiado. Faça o backup de novo quando quiser."
	default:
		p.Title = "O backup não foi concluído"
		p.Detail = "Veja a mensagem técnica e o log abaixo para identificar a causa."
	}
	return p
}

// step é um passo de um processo (execução ou configuração do destino).
type step struct {
	Label string
	State string // done, current, failed ou todo
}

// runSteps mostra em que ponto a execução está, a partir do status e do log.
func runSteps(run store.Run, logs []store.LogLine) []step {
	labels := []string{"Na fila", "Copiando e enviando", "Removendo backups antigos", "Concluído"}
	at := 1
	for _, l := range logs {
		if runner.Saved(l) {
			at = 2
		}
	}
	switch run.Status {
	case store.StatusQueued:
		at = 0
	case store.StatusSuccess:
		at = len(labels)
	}
	out := make([]step, len(labels))
	for i, l := range labels {
		out[i] = step{Label: l, State: "todo"}
		switch {
		case i < at:
			out[i].State = "done"
		case i == at && run.Active():
			out[i].State = "current"
		case i == at:
			out[i].State = "failed"
		}
	}
	return out
}
