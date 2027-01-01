package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/executor"
	"github.com/railsoncosmo/hub-backup/internal/fleet"
)

// agent roda nos outros servidores: conecta-se ao painel e faz os backups dali. Não
// acessa o Docker: pede as cópias ao executor.
// O comando pronto sai do painel, em Servidores › Adicionar servidor.
func agent(args []string) error {
	fs := flag.NewFlagSet("agent", flag.ExitOnError)
	panel := fs.String("panel", "", "endereço do painel (só na primeira vez)")
	code := fs.String("code", os.Getenv("BACKUP_AGENT_CODE"), "código de uso único gerado no painel (só na primeira vez)")
	dir := fs.String("data", "/var/lib/hub-backup-agent", "pasta onde o agente guarda a identidade dele")
	socket := fs.String("socket", executorSocket, "onde fica o executor, que acessa o Docker")
	enrollOnly := fs.Bool("enroll-only", false, "só cadastra este servidor e sai")
	allowHTTP := fs.Bool("allow-http", false, "aceita um painel sem HTTPS fora desta máquina (os dados passam sem criptografia)")
	_ = fs.Parse(args)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if *code != "" {
		url, err := fleet.CheckPanelURL(*panel, *allowHTTP)
		if err != nil {
			return err
		}
		id, err := fleet.Enroll(ctx, url, *code, *dir)
		if err != nil {
			return err
		}
		log.Printf("servidor cadastrado no painel como %s", id.Name)
	}
	if *enrollOnly {
		return nil
	}
	id, err := fleet.LoadIdentity(*dir)
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("este servidor ainda não foi cadastrado: gere o comando no painel, em Servidores › Adicionar servidor")
	}
	if err != nil {
		return fmt.Errorf("lendo a identidade do agente: %w", err)
	}
	if _, err := fleet.CheckPanelURL(id.Panel, *allowHTTP); err != nil {
		return err
	}

	_ = os.RemoveAll(filepath.Join(*dir, "tmp")) // usado por versões anteriores
	host := executor.Client{Socket: *socket}
	a := &fleet.Agent{Identity: id, Host: host, Info: func(ctx context.Context) fleet.Info {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		name, _ := os.Hostname()
		d, err := host.Info(ctx)
		for ; err != nil && ctx.Err() == nil; d, err = host.Info(ctx) { // o executor pode ainda estar abrindo
			select {
			case <-ctx.Done():
			case <-time.After(300 * time.Millisecond):
			}
		}
		if err != nil {
			log.Print(err)
		}
		return fleet.Info{Hostname: name, OS: runtime.GOOS, Arch: runtime.GOARCH, Docker: d.Docker, Isolated: true, CanStop: d.CanStop}
	}}
	a.Run(ctx)
	log.Print("encerrado")
	return nil
}
