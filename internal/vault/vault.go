// Package vault guarda os backups na conta (S3, R2 ou Google Drive), um arquivo
// comum para cada um, com o rclone rodando em containers temporários.
//
// As credenciais vão num --env-file temporário (600), apagado ao fim: nunca
// aparecem na linha de comando (ps) nem no log.
package vault

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Prefix é o começo do nome dos containers temporários do app.
const Prefix = "hub-backup-tmp-"

type Vault struct {
	Docker     string
	Image      string        // rclone/rclone
	TmpDir     string        // onde ficam os env-files temporários
	Owner      string        // identifica este painel nos containers dele
	CancelWait time.Duration // quanto o rclone tem para parar sozinho; 0 = 10 s
}

// Target é uma conta pronta para uso.
type Target struct {
	Root string            // começo dos endereços para o rclone: "backup:bucket/" ou "gdrive:"
	Path string            // pasta dos backups
	Env  map[string]string // credenciais
}

// File é um arquivo guardado.
type File struct {
	Name string
	Size int64
}

var rePath = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*(/[A-Za-z0-9_][A-Za-z0-9._-]*)*$`)

var errBadPath = errors.New("caminho de backup inválido")

// ValidPath confere o caminho de um arquivo dentro da conta.
func ValidPath(p string) bool { return rePath.MatchString(p) && len(p) < 900 }

// parts de 32 MB: o S3 aceita 10 mil, ou uns 300 GB por arquivo.
var backendFlags = []string{"--config=", "--s3-chunk-size=32M", "--s3-upload-concurrency=2", "--drive-chunk-size=32M", "--drive-use-trash=false"}

// Upload envia tudo o que vier de r e confere o tamanho. Se r falhar no meio, nada
// fica guardado. Ao voltar, r pode não ter sido lido até o fim: feche-o.
func (v *Vault) Upload(ctx context.Context, t Target, file string, r io.Reader) (int64, error) {
	n, err := v.send(ctx, t, file, r)
	if err == nil {
		var f *File
		if f, err = v.Stat(ctx, t, file); err == nil && (f == nil || f.Size != n) {
			err = errors.New("o arquivo chegou incompleto à conta")
		}
	}
	if err != nil {
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		_ = v.Delete(dctx, t, file)
		return n, err
	}
	return n, nil
}

type source struct {
	r   io.Reader
	n   int64
	err error
}

func (s *source) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	s.n += int64(n)
	if err != nil && err != io.EOF {
		s.err = err
	}
	return n, err
}

func (v *Vault) send(ctx context.Context, t Target, file string, r io.Reader) (int64, error) {
	if !ValidPath(file) {
		return 0, errBadPath
	}
	c, err := v.command(t, true, "rcat", t.Root+file)
	if err != nil {
		return 0, err
	}
	defer c.clean()
	in, err := c.cmd.StdinPipe()
	if err != nil {
		return 0, err
	}
	if err := c.cmd.Start(); err != nil {
		return 0, err
	}
	src := &source{r: r}
	copied, exited := make(chan error, 1), make(chan error, 1)
	go func() { _, err := io.Copy(in, src); copied <- err }()
	go func() { exited <- c.cmd.Wait() }()
	// Fechar a entrada diz ao rclone que o arquivo acabou, e ele o guardaria pela
	// metade. Numa falha, o container para antes disso.
	abort := func(cause error) (int64, error) {
		v.stop(c, exited)
		in.Close()
		return 0, cause
	}
	select {
	case <-ctx.Done():
		return abort(ctx.Err())
	case err := <-exited:
		return 0, c.fail("enviando", err)
	case <-copied:
		if src.err != nil {
			return abort(src.err)
		}
		in.Close() // tudo lido, ou o rclone parou de aceitar dados
	}
	select {
	case <-ctx.Done():
		return abort(ctx.Err())
	case err := <-exited:
		if err != nil {
			return 0, c.fail("enviando", err)
		}
	}
	return src.n, nil
}

// Move dá ao arquivo o nome definitivo.
func (v *Vault) Move(ctx context.Context, t Target, from, to string) error {
	if !ValidPath(from) || !ValidPath(to) {
		return errBadPath
	}
	_, err := v.run(ctx, t, nil, "moveto", t.Root+from, t.Root+to)
	return err
}

// List devolve os arquivos de uma pasta; vazio se ela não existe.
func (v *Vault) List(ctx context.Context, t Target, dir string) ([]File, error) {
	if !ValidPath(dir) {
		return nil, errBadPath
	}
	var out bytes.Buffer
	code, err := v.run(ctx, t, &out, "lsjson", "--files-only", "--no-modtime", "--no-mimetype", t.Root+dir)
	if notFound(code) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []File
	err = json.Unmarshal(out.Bytes(), &list)
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list, err
}

// Stat devolve nil se o arquivo não existe.
func (v *Vault) Stat(ctx context.Context, t Target, file string) (*File, error) {
	list, err := v.List(ctx, t, path.Dir(file))
	for _, f := range list {
		if f.Name == path.Base(file) {
			return &f, err
		}
	}
	return nil, err
}

func (v *Vault) Delete(ctx context.Context, t Target, file string) error {
	if !ValidPath(file) {
		return errBadPath
	}
	code, err := v.run(ctx, t, nil, "deletefile", t.Root+file)
	if notFound(code) {
		return nil
	}
	return err
}

// Read escreve em w um arquivo guardado.
func (v *Vault) Read(ctx context.Context, t Target, file string, w io.Writer) error {
	if !ValidPath(file) {
		return errBadPath
	}
	_, err := v.run(ctx, t, w, "cat", t.Root+file)
	return err
}

// Test confere se dá para gravar, ler e apagar.
func (v *Vault) Test(ctx context.Context, t Target) error {
	file, want := fmt.Sprintf("%s/teste-%08x.txt", t.Path, rand.Uint32()), "teste de conexão\n"
	if _, err := v.Upload(ctx, t, file, strings.NewReader(want)); err != nil {
		return err
	}
	var got bytes.Buffer
	if err := v.Read(ctx, t, file, &got); err != nil {
		return err
	}
	if got.String() != want {
		return errors.New("o arquivo de teste voltou diferente do que foi enviado")
	}
	return v.Delete(ctx, t, file)
}

// Clean remove os containers que sobraram se o app caiu. Chame antes do primeiro uso.
func (v *Vault) Clean(ctx context.Context) {
	ids, _ := exec.CommandContext(ctx, v.Docker, "ps", "-aq", "--filter", "label="+v.label()).Output()
	if list := strings.Fields(string(ids)); len(list) > 0 {
		_ = exec.CommandContext(ctx, v.Docker, append([]string{"rm", "-f"}, list...)...).Run()
	}
}

func (v *Vault) label() string { return "hub-backup=" + v.Owner }

// notFound: códigos de saída do rclone para pasta e arquivo inexistentes.
func notFound(code int) bool { return code == 3 || code == 4 }

// ---------- execução ----------

type command struct {
	cmd    *exec.Cmd
	name   string
	env    string
	stderr tail
}

func (c *command) clean() { os.Remove(c.env) }

func (c *command) fail(what string, err error) error {
	if err == nil {
		err = errors.New("parou antes da hora")
	}
	return fmt.Errorf("%s: %w: %s", what, err, c.stderr.String())
}

func (v *Vault) command(t Target, stdin bool, args ...string) (*command, error) {
	if t.Root == "" {
		return nil, errors.New("conexão sem endereço configurado")
	}
	env, err := v.writeEnvFile(t.Env)
	if err != nil {
		return nil, fmt.Errorf("preparando credenciais: %w", err)
	}
	c := &command{name: fmt.Sprintf("%s%08x", Prefix, rand.Uint32()), env: env}
	a := []string{"run", "--rm", "--log-driver", "none", "--name", c.name, "--label", v.label(), "--env-file", env, "--cap-drop", "ALL", "--security-opt", "no-new-privileges"}
	if stdin {
		a = append(a, "-i")
	}
	a = append(append(append(a, v.Image), args[0]), backendFlags...)
	c.cmd = exec.Command(v.Docker, append(a, args[1:]...)...)
	c.cmd.Stderr = &c.stderr
	c.cmd.WaitDelay = 10 * time.Second
	return c, nil
}

// run executa um comando e devolve o código de saída dele.
func (v *Vault) run(ctx context.Context, t Target, stdout io.Writer, args ...string) (int, error) {
	c, err := v.command(t, false, args...)
	if err != nil {
		return 0, err
	}
	defer c.clean()
	broken := make(chan struct{}, 1) // quem recebia os dados desistiu
	if stdout != nil {
		c.cmd.Stdout = &sink{w: stdout, broken: broken}
	}
	if err := c.cmd.Start(); err != nil {
		return 0, err
	}
	exited := make(chan error, 1)
	go func() { exited <- c.cmd.Wait() }()
	select {
	case <-ctx.Done():
		v.stop(c, exited)
		return 0, ctx.Err()
	case <-broken:
		v.stop(c, exited)
		return 0, io.ErrClosedPipe
	case err := <-exited:
		if err == nil {
			return 0, nil
		}
		code := 0
		var e *exec.ExitError
		if errors.As(err, &e) {
			code = e.ExitCode()
		}
		return code, c.fail("rclone "+args[0], err)
	}
}

type sink struct {
	w      io.Writer
	broken chan struct{}
}

func (s *sink) Write(p []byte) (int, error) {
	n, err := s.w.Write(p)
	if err != nil {
		select {
		case s.broken <- struct{}{}:
		default:
		}
	}
	return n, err
}

// stop interrompe o rclone. O sinal chega a ele pelo docker e permite que descarte
// as partes já enviadas, que o S3 cobraria.
func (v *Vault) stop(c *command, exited <-chan error) {
	_ = c.cmd.Process.Signal(os.Interrupt)
	wait := v.CancelWait
	if wait == 0 {
		wait = 10 * time.Second
	}
	select {
	case <-exited:
	case <-time.After(wait):
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, v.Docker, "rm", "-f", c.name).Run()
}

// writeEnvFile grava as variáveis num arquivo 600 temporário, no formato do
// --env-file do Docker: CHAVE=valor por linha, sem aspas.
func (v *Vault) writeEnvFile(env map[string]string) (string, error) {
	if err := os.MkdirAll(v.TmpDir, 0o700); err != nil {
		return "", err
	}
	var b strings.Builder
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if strings.ContainsAny(env[k], "\r\n") {
			return "", fmt.Errorf("variável %s com quebra de linha", k)
		}
		b.WriteString(k + "=" + env[k] + "\n")
	}
	f, err := os.CreateTemp(v.TmpDir, "conta-*.env")
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.WriteString(b.String()); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// tail guarda só o fim do que o rclone escreve em stderr.
type tail struct{ b []byte }

func (l *tail) Write(p []byte) (int, error) {
	l.b = append(l.b, p...)
	if over := len(l.b) - 4*1024; over > 0 {
		l.b = l.b[over:]
	}
	return len(p), nil
}

func (l *tail) String() string { return strings.TrimSpace(strings.ToValidUTF8(string(l.b), "")) }
