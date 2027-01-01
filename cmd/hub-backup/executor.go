package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/railsoncosmo/hub-backup/internal/config"
	"github.com/railsoncosmo/hub-backup/internal/engine"
	"github.com/railsoncosmo/hub-backup/internal/executor"
	"github.com/railsoncosmo/hub-backup/internal/source"
	"github.com/railsoncosmo/hub-backup/internal/vault"
)

const executorSocket = "/run/hub-backup-executor/executor.sock"

// runExecutor é a parte com acesso ao Docker nos outros servidores. Roda sem rede,
// e só o agente fala com ela.
func runExecutor(args []string) error {
	fs := flag.NewFlagSet("executor", flag.ExitOnError)
	socket := fs.String("socket", executorSocket, "onde o agente fala com o executor")
	docker := fs.String("docker", "", "caminho do docker (padrão: o do PATH)")
	allowStop := fs.Bool("allow-stop", false, "permite que um backup de volume pare containers durante a cópia")
	state := fs.String("state", os.Getenv("STATE_DIRECTORY"), "onde anotar os containers parados, para religá-los depois de uma queda")
	_ = fs.Parse(args)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	bin := *docker
	if bin == "" {
		var err error
		if bin, err = exec.LookPath("docker"); err != nil {
			return errors.New("o Docker não foi encontrado neste servidor")
		}
	}
	const owner = "executor"
	cctx, cleaned := context.WithTimeout(ctx, 10*time.Second)
	(&vault.Vault{Docker: bin, Owner: owner}).Clean(cctx) // containers que sobraram de uma queda
	cleaned()
	var journal *engine.Journal
	if *state != "" {
		journal = &engine.Journal{Dir: *state}
		journal.Recover(ctx, source.Docker{Bin: bin}, log.Printf, func(c string) {
			log.Printf("ATENÇÃO: o container %s ficou parado depois de um backup interrompido e não voltou", c)
		})
	} else if *allowStop {
		log.Print("aviso: sem -state, um container parado por um backup não é religado se este programa cair")
	}
	l, err := executor.Listen(*socket)
	if err != nil {
		return err
	}
	log.Printf("executor pronto (parar containers: %t)", *allowStop)
	srv := &executor.Server{Engine: engine.Engine{Docker: source.Docker{Bin: bin}, Image: config.RcloneImage, Owner: owner, Journal: journal}, AllowStop: *allowStop}
	err = srv.Serve(ctx, l)
	log.Print("encerrado")
	return err
}
