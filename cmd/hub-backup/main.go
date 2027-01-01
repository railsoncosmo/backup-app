// hub-backup: serviço de backup de containers para S3, R2 e Google Drive, com painel web.
//
//	hub-backup serve         -config /etc/hub-backup/config.json
//	hub-backup hash-password                                         (gera admin.password_hash)
//	hub-backup gen-secret                                            (gera session_secret e secret_key)
//	hub-backup show-password -config … [nome da conexão]             (senha dos backups do formato antigo)
//	hub-backup reset-password -config …                                (esqueceu a senha: cria uma provisória)
//	hub-backup disable-2fa   -config …                                (perdeu o celular e os códigos)
//	hub-backup agent         -panel https://… -code …                  (nos outros servidores; o painel gera o comando)
//	hub-backup executor                                              (nos outros servidores: a parte que acessa o Docker)
//
// Os destinos (AWS S3, Cloudflare R2, Google Drive) são cadastrados no painel.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/auth"
	"github.com/railsoncosmo/hub-backup/internal/config"
	"github.com/railsoncosmo/hub-backup/internal/dest"
	"github.com/railsoncosmo/hub-backup/internal/engine"
	"github.com/railsoncosmo/hub-backup/internal/events"
	"github.com/railsoncosmo/hub-backup/internal/fleet"
	"github.com/railsoncosmo/hub-backup/internal/notify"
	"github.com/railsoncosmo/hub-backup/internal/runner"
	"github.com/railsoncosmo/hub-backup/internal/scheduler"
	"github.com/railsoncosmo/hub-backup/internal/secret"
	"github.com/railsoncosmo/hub-backup/internal/source"
	"github.com/railsoncosmo/hub-backup/internal/store"
	"github.com/railsoncosmo/hub-backup/internal/vault"
	"github.com/railsoncosmo/hub-backup/internal/web"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	if len(os.Args) < 2 {
		usage()
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "serve":
		err = serve(args)
	case "init-repo":
		err = errors.New("init-repo foi substituído pelo painel: crie a conexão em Minhas conexões ")
	case "hash-password":
		err = hashPassword()
	case "show-password":
		err = showPassword(args)
	case "reset-password":
		err = resetPassword(args)
	case "disable-2fa":
		err = disable2FA(args)
	case "agent":
		err = agent(args)
	case "executor":
		err = runExecutor(args)
	case "gen-secret":
		b := make([]byte, 32)
		_, _ = rand.Read(b)
		fmt.Println(hex.EncodeToString(b))
	default:
		usage()
	}
	if err != nil {
		log.Fatal(err)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "uso: hub-backup serve|agent|executor|hash-password|gen-secret|show-password|reset-password|disable-2fa [-config arquivo]")
	os.Exit(2)
}

func loadConfig(args []string, create bool) (*config.Config, error) {
	fs := flag.NewFlagSet("hub-backup", flag.ExitOnError)
	path := fs.String("config", "", "arquivo de configuração (padrão: "+defaultConfig+")")
	_ = fs.Parse(args)
	return readConfig(*path, create)
}

const defaultConfig = "/etc/hub-backup/config.json"

// readConfig: sem arquivo informado, a imagem Docker usa a pasta de BACKUP_DATA. Só o
// serve cria as chaves (create).
func readConfig(file string, create bool) (*config.Config, error) {
	if dir := os.Getenv("BACKUP_DATA"); file == "" && dir != "" {
		if !create {
			return config.LoadData(dir, nil)
		}
		return config.LoadData(dir, func() string {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			return source.Docker{Bin: "/usr/local/bin/docker"}.MachineName(ctx)
		})
	}
	if file == "" {
		file = defaultConfig
	}
	if st, err := os.Stat(file); err == nil && st.Mode().Perm()&0o077 != 0 {
		log.Printf("aviso: %s tem as chaves do painel e pode ser lido por outros usuários. Corrija com: chmod 600 %s", file, file)
	}
	return config.Load(file)
}

func serve(args []string) error {
	cfg, err := loadConfig(args, true)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(cfg.DBPath())
	if err != nil {
		return fmt.Errorf("abrindo banco: %w", err)
	}
	defer st.Close()
	first, err := web.Provision(ctx, st, cfg)
	if err != nil {
		return fmt.Errorf("criando a senha provisória: %w", err)
	}
	interrupted, err := st.MarkInterrupted(ctx)
	if err != nil {
		return fmt.Errorf("fechando execuções interrompidas: %w", err)
	}
	if n := len(interrupted); n > 0 {
		log.Printf("%d execução(ões) marcadas como interrompidas (serviço reiniciou)", n)
	}

	box, err := secret.New(cfg.SecretKey)
	if err != nil {
		return err
	}
	ds := &dest.Service{Store: st, Box: box}
	if _, err := ds.List(ctx); err != nil {
		return fmt.Errorf("lendo as conexões (a secret_key mudou?): %w", err)
	}
	// env-files com credenciais que sobraram de uma queda
	_ = os.RemoveAll(cfg.TmpDir())

	dbPath, _ := filepath.Abs(cfg.DBPath())
	vt := &vault.Vault{Docker: cfg.DockerBin, Image: cfg.RcloneImage, TmpDir: cfg.TmpDir(),
		Owner: auth.Digest(dbPath + "|" + cfg.SecretKey)[:16]} // pode haver mais de um painel no mesmo Docker
	cctx, cleaned := context.WithTimeout(ctx, 10*time.Second) // antes de qualquer backup começar
	vt.Clean(cctx)
	cleaned()
	run := runner.New(ctx, st, vt, source.Docker{Bin: cfg.DockerBin}, ds, cfg.Host, cfg.Location, cfg.MaxRun(), cfg.WebhookURL)
	run.Events = events.NewHub()
	tell := &notify.Service{Store: st, Box: box, Location: cfg.Location, Host: cfg.Host, Bytes: runner.HumanBytes}
	run.Notifier = tell
	run.Journal = &engine.Journal{Dir: filepath.Join(cfg.DataDir, "parados")}
	run.Journal.Recover(ctx, run.Docker, log.Printf, func(c string) { // antes de qualquer backup começar
		run.Attention("interrompido", "O container "+c+" ficou parado depois de um backup interrompido e não voltou. Ligue-o no servidor.")
	})
	run.Interrupted(interrupted)
	if cfg.HeartbeatURL != "" {
		go run.Heartbeat(cfg.HeartbeatURL, 5*time.Minute)
	}
	hub := fleet.NewHub(st, run.Events)
	hub.MaxUpload = cfg.MaxUploadGB << 30
	run.Servers = hub
	go run.Docker.WatchContainers(ctx, func() { run.Events.Publish(events.Event{Type: events.TypeContainer}) })
	sched := scheduler.New(cfg.Location, st, run)
	if err := sched.Start(ctx); err != nil {
		return err
	}

	srv, err := web.New(cfg, st, run, sched, vt, ds)
	if err != nil {
		return err
	}
	srv.Fleet, srv.Notify = hub, tell
	if cfg.Container {
		sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		srv.SelfName = run.Docker.SelfName(sctx)
		cancel()
	}
	// WriteTimeout longo: na 1ª vez, testar uma conexão baixa a imagem do rclone.
	httpSrv := &http.Server{Addr: cfg.Listen, Handler: srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 10 * time.Minute}

	go func() {
		if cfg.Container {
			log.Printf("painel no ar em http://IP-DO-SERVIDOR, na porta publicada (máquina %s, fuso %s)", cfg.Host, cfg.Timezone)
		} else {
			log.Printf("painel em http://%s (fuso %s)", cfg.Listen, cfg.Timezone)
		}
		if first { // a senha não vai para o log, que costuma ser copiado para outros lugares
			log.Printf("primeiro acesso: entre com o usuário %q. Veja a senha provisória com: %s", cfg.Admin.User, web.InitialPasswordCommand(cfg, srv.SelfName))
		}
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("http: %v", err)
			stop()
		}
	}()

	<-ctx.Done()
	log.Print("desligando: parando agendador e painel…")
	sched.Stop()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	run.Wait() // execuções em andamento recebem o cancelamento e são marcadas como interrompidas
	log.Print("encerrado")
	return nil
}

// showPassword recupera a senha de uma conexão antiga, para abrir com o restic os backups do
// formato anterior. Só a senha vai para a saída padrão: dá para usar | pbcopy.
func showPassword(args []string) error {
	fs := flag.NewFlagSet("show-password", flag.ExitOnError)
	path := fs.String("config", "", "arquivo de configuração")
	_ = fs.Parse(args)
	cfg, err := readConfig(*path, false)
	if err != nil {
		return err
	}
	if _, err := os.Stat(cfg.DBPath()); err != nil {
		return fmt.Errorf("banco não encontrado: %w", err)
	}
	st, err := store.Open(cfg.DBPath())
	if err != nil {
		return fmt.Errorf("abrindo banco: %w", err)
	}
	defer st.Close()
	box, err := secret.New(cfg.SecretKey)
	if err != nil {
		return err
	}
	list, err := (&dest.Service{Store: st, Box: box}).List(context.Background())
	if err != nil {
		return fmt.Errorf("lendo as conexões (a secret_key mudou?): %w", err)
	}
	var names []string
	for _, d := range list {
		if name := fs.Arg(0); name == d.Name || name == "" && len(list) == 1 {
			password := d.Secrets.ResticPassword
			if password == "" {
				password = d.Secrets.OldPassword
			}
			if password == "" {
				return fmt.Errorf("a conexão %q nunca teve senha: use restic --insecure-no-password", d.Name)
			}
			fmt.Fprintf(os.Stderr, "Senha da conexão %q:\n", d.Name)
			fmt.Println(password)
			return nil
		}
		names = append(names, fmt.Sprintf("%q", d.Name))
	}
	if len(names) == 0 {
		return errors.New("nenhuma conexão cadastrada")
	}
	return fmt.Errorf("informe o nome da conexão: %s", strings.Join(names, ", "))
}

// disable2FA é a saída para quem perdeu o celular e os códigos de recuperação.
// Exige acesso ao servidor, então não enfraquece o login. Vale na hora.
func disable2FA(args []string) error {
	cfg, st, err := openStore(args)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.DisableTwoFactor(context.Background(), cfg.Admin.User); err != nil {
		return err
	}
	fmt.Println("Verificação em duas etapas desativada. Entre com a senha e ative de novo em Meu perfil.")
	return nil
}

// resetPassword é a saída para quem esqueceu a senha. As duas etapas continuam valendo.
func resetPassword(args []string) error {
	cfg, st, err := openStore(args)
	if err != nil {
		return err
	}
	defer st.Close()
	pass, err := web.NewTemporaryPassword(context.Background(), st, cfg)
	if err != nil {
		return err
	}
	fmt.Printf("Usuário: %s\nSenha provisória: %s\n\nA senha anterior não vale mais, e as sessões foram encerradas. Ao entrar, o painel pede uma nova.\n", cfg.Admin.User, pass)
	return nil
}

func openStore(args []string) (*config.Config, *store.Store, error) {
	cfg, err := loadConfig(args, false)
	if err != nil {
		return nil, nil, err
	}
	if _, err := os.Stat(cfg.DBPath()); err != nil {
		return nil, nil, fmt.Errorf("banco não encontrado: %w", err)
	}
	st, err := store.Open(cfg.DBPath())
	if err != nil {
		return nil, nil, fmt.Errorf("abrindo banco: %w", err)
	}
	return cfg, st, nil
}

func hashPassword() error {
	fmt.Fprint(os.Stderr, "Senha do painel (será exibida enquanto digita): ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return err
	}
	pass := strings.TrimRight(line, "\r\n")
	if len(pass) < 12 {
		return errors.New("use pelo menos 12 caracteres")
	}
	h, err := auth.HashPassword(pass)
	if err != nil {
		return err
	}
	fmt.Println(h)
	return nil
}
