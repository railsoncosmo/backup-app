BIN := hub-backup

AIR := github.com/air-verse/air@v1.68.0

.PHONY: image build agent test deps run dev

deps:
	go mod tidy

# Binário estático para a VPS (sem CGO: o SQLite é puro Go)
build:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/$(BIN) ./cmd/hub-backup

# Programas que o painel entrega aos outros servidores (fica em data_dir/agents)
AGENTS := .data/agents
agent:
	mkdir -p $(AGENTS)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o $(AGENTS)/hub-backup-linux-amd64 ./cmd/hub-backup
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o $(AGENTS)/hub-backup-linux-arm64 ./cmd/hub-backup

# Imagem Docker desta máquina. Para publicar, use buildx com linux/amd64,linux/arm64.
image:
	docker build -t hub-backup:latest .

test:
	go test ./...

# Desenvolvimento local
run:
	go run ./cmd/hub-backup serve -config ./config.dev.json

# Igual ao run, mas recompila e reinicia sozinho a cada arquivo salvo.
# Reiniciar interrompe um backup em andamento.
dev:
	go run $(AIR) -c .air.toml
