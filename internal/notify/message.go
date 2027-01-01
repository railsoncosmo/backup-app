package notify

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Var é uma informação que o usuário pode pôr na mensagem como {{nome}}.
type Var struct{ Name, Desc, Sample string }

// Vars lista as variáveis na ordem em que aparecem na tela.
func Vars() []Var {
	return []Var{
		{"backup", "Nome do backup", "Banco da loja"},
		{"status", "Resultado", "Sucesso"},
		{"tipo", "O que foi copiado", "PostgreSQL"},
		{"servidor", "Onde rodou", "vps-01"},
		{"conexao", "Conta onde foi guardado", "Drive da empresa"},
		{"arquivo", "Caminho do arquivo na conta", "backups/vps-01/banco-da-loja/2026-12-26_1800.sql.gz"},
		{"tamanho", "Tamanho do arquivo", "48.2 MiB"},
		{"duracao", "Quanto tempo levou", "1 min 12 s"},
		{"inicio", "Quando começou", "26/12/2026 18:00"},
		{"fim", "Quando terminou", "26/12/2026 18:01"},
		{"erro", "Motivo da falha", "container loja-db não está rodando"},
		{"execucao", "Número da execução", "42"},
	}
}

const (
	DefaultSuccess = `✅ Backup concluído: {{backup}}

Servidor: {{servidor}}
Tamanho: {{tamanho}}
Duração: {{duracao}}
Terminou: {{fim}}
Arquivo: {{arquivo}}`

	DefaultFailure = `❌ Falha no backup: {{backup}}

Servidor: {{servidor}}
Quando: {{fim}}
Erro: {{erro}}`

	maxTemplate = 2000
)

var reVar = regexp.MustCompile(`\{\{\s*([^{}]*?)\s*\}\}`)

// Render troca as variáveis numa passada só: um valor que contenha {{…}} sai como veio.
func Render(tpl string, vals map[string]string) string {
	return reVar.ReplaceAllStringFunc(tpl, func(m string) string {
		if v, ok := vals[reVar.FindStringSubmatch(m)[1]]; ok {
			if v == "" {
				return "—"
			}
			return v
		}
		return m
	})
}

// Check devolve o problema de um modelo, ou vazio.
func Check(tpl string) string {
	if strings.TrimSpace(tpl) == "" {
		return "Escreva a mensagem."
	}
	if utf8.RuneCountInString(tpl) > maxTemplate {
		return fmt.Sprintf("Use no máximo %d caracteres.", maxTemplate)
	}
	known := Samples()
	for _, m := range reVar.FindAllStringSubmatch(tpl, -1) {
		if _, ok := known[m[1]]; !ok {
			return fmt.Sprintf("A variável {{%s}} não existe.", m[1])
		}
	}
	return ""
}

// Samples são valores de exemplo, para a prévia e o teste.
func Samples() map[string]string {
	out := map[string]string{}
	for _, v := range Vars() {
		out[v.Name] = v.Sample
	}
	return out
}

func duration(d time.Duration) string {
	s := int(d.Round(time.Second).Seconds())
	switch {
	case s < 60:
		return fmt.Sprintf("%d s", s)
	case s < 3600:
		return fmt.Sprintf("%d min %d s", s/60, s%60)
	}
	return fmt.Sprintf("%d h %d min", s/3600, s%3600/60)
}
