// Package source monta os comandos que leem os dados: o dump dos bancos que rodam
// em containers e o .tar dos volumes.
//
// Senhas nunca saem do container: os comandos leem as variáveis de ambiente
// que a própria imagem oficial do banco já define.
package source

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/store"
)

var validName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

// ValidName protege contra injeção de argumentos (nomes vêm do painel).
func ValidName(s string) bool { return validName.MatchString(s) }

type Docker struct{ Bin string }

// Ext é a extensão do arquivo de backup de cada tipo.
func Ext(jobType string) string {
	switch jobType {
	case store.TypePostgres, store.TypeMySQL:
		return ".sql.gz"
	case store.TypeMongo:
		return ".archive.gz"
	}
	return ".tar.gz"
}

// VolumesCommand devolve o comando que escreve um .tar com uma pasta por volume,
// montados somente leitura. name é o nome do container temporário.
func (d Docker) VolumesCommand(ctx context.Context, volumes []string, image, name, label string) (*exec.Cmd, error) {
	if len(volumes) == 0 {
		return nil, fmt.Errorf("nada para copiar")
	}
	// Sem rede e só com a permissão de ler os arquivos de qualquer usuário. Sem log: o
	// Docker guardaria em disco uma cópia de tudo o que passa pela saída.
	args := []string{"run", "--rm", "--log-driver", "none", "--name", name, "--label", label, "--network", "none", "--cap-drop", "ALL", "--cap-add", "DAC_READ_SEARCH",
		"--security-opt", "no-new-privileges", "--entrypoint", "tar"}
	tar := []string{image, "-C", "/data", "-cf", "-"}
	for _, v := range volumes {
		if !ValidName(v) {
			return nil, fmt.Errorf("nome de volume inválido: %q", v)
		}
		args, tar = append(args, "-v", v+":/data/"+v+":ro"), append(tar, v)
	}
	cmd := exec.CommandContext(ctx, d.Bin, append(args, tar...)...)
	cmd.WaitDelay = 30 * time.Second
	cmd.Cancel = func() error { // matar só o docker deixaria o container lendo sozinho
		// Nesta ordem: com a saída presa num leitor que já parou, o rm ficaria esperando.
		err := cmd.Process.Kill()
		rctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = exec.CommandContext(rctx, d.Bin, "rm", "-f", name).Run()
		return err
	}
	return cmd, nil
}

// DumpCommand devolve o comando de dump.
func (d Docker) DumpCommand(ctx context.Context, job store.Job) (*exec.Cmd, error) {
	sp := job.Spec
	if !ValidName(sp.Container) || (sp.DBName != "" && !ValidName(sp.DBName)) || (sp.DBUser != "" && !ValidName(sp.DBUser)) {
		return nil, fmt.Errorf("container/banco/usuário com caracteres inválidos")
	}

	var args []string
	switch job.Type {
	case store.TypePostgres:
		user := sp.DBUser
		if user == "" {
			user = "postgres"
		}
		script := `PGPASSWORD="${PGPASSWORD:-$POSTGRES_PASSWORD}" exec "$@"`
		if sp.DBName == "" {
			args = []string{"exec", sp.Container, "sh", "-c", script, "sh", "pg_dumpall", "-U", user, "--clean", "--if-exists"}
		} else {
			args = []string{"exec", sp.Container, "sh", "-c", script, "sh", "pg_dump", "-U", user, "--clean", "--if-exists", sp.DBName}
		}

	case store.TypeMySQL: // MySQL e MariaDB (imagens oficiais)
		script := `p="${MYSQL_ROOT_PASSWORD:-$MARIADB_ROOT_PASSWORD}"; ` +
			`d="$(command -v mysqldump || command -v mariadb-dump)"; ` +
			`MYSQL_PWD="$p" exec "$d" -uroot --single-transaction --routines --triggers --events "$@"`
		dbArgs := []string{"--all-databases"}
		if sp.DBName != "" {
			dbArgs = []string{"--databases", sp.DBName}
		}
		args = append([]string{"exec", sp.Container, "sh", "-c", script, "sh"}, dbArgs...)

	case store.TypeMongo:
		script := `if [ -n "$MONGO_INITDB_ROOT_USERNAME" ]; then ` +
			// pela entrada: com -p, a senha apareceria na lista de processos do servidor
			`printf '%s\n' "$MONGO_INITDB_ROOT_PASSWORD" | mongodump --archive --quiet -u "$MONGO_INITDB_ROOT_USERNAME" --authenticationDatabase admin "$@"; exit; fi; ` +
			`exec mongodump --archive --quiet "$@"`
		args = []string{"exec", sp.Container, "sh", "-c", script, "sh"}
		if sp.DBName != "" {
			args = append(args, "--db", sp.DBName)
		}

	default:
		return nil, fmt.Errorf("tipo %q não gera dump", job.Type)
	}

	cmd := exec.CommandContext(ctx, d.Bin, args...)
	cmd.WaitDelay = 30 * time.Second
	return cmd, nil
}

// Version devolve a versão do Docker, ou vazio se ele não responder.
func (d Docker) Version(ctx context.Context) string {
	out, _ := exec.CommandContext(ctx, d.Bin, "version", "--format", "{{.Server.Version}}").Output()
	return strings.TrimSpace(string(out))
}

// CheckVolume falha se o volume não existe. Sem isto, o docker run criaria um vazio
// com esse nome, e o backup "daria certo".
func (d Docker) CheckVolume(ctx context.Context, name string) error {
	if !ValidName(name) {
		return fmt.Errorf("nome de volume inválido: %q", name)
	}
	if _, err := exec.CommandContext(ctx, d.Bin, "volume", "inspect", name).Output(); err != nil {
		return fmt.Errorf("volume %s: %w", name, cmdErr(err))
	}
	return nil
}

// Stop/Start: usados quando o job pede para parar containers durante a cópia
// dos volumes (consistência de arquivos que mudam o tempo todo).
func (d Docker) Stop(ctx context.Context, name string) error {
	return exec.CommandContext(ctx, d.Bin, "stop", "--time", "60", name).Run()
}

// IsRunning diz se o container está ligado agora.
func (d Docker) IsRunning(ctx context.Context, name string) (bool, error) {
	out, err := exec.CommandContext(ctx, d.Bin, "inspect", "--format", "{{.State.Running}}", name).Output()
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) == "true", nil
}

func (d Docker) Start(ctx context.Context, name string) error {
	return exec.CommandContext(ctx, d.Bin, "start", name).Run()
}
