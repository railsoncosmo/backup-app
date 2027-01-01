// Package config carrega a configuração do serviço a partir de um arquivo JSON.
//
// Os destinos dos backups (S3, R2, Google Drive) e suas credenciais são
// cadastrados no painel e ficam no SQLite, criptografados com secret_key.
package config

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"time"
	_ "time/tzdata" // fusos embutidos no binário (build estático)
)

// RcloneImage é a imagem padrão; o agente dos outros servidores usa sempre esta. O
// sha256 fixa o conteúdo: uma imagem trocada com o mesmo nome não seria aceita.
const RcloneImage = "rclone/rclone:1.76.1@sha256:62dae32d3bf7a5d665b6bdb184ae8a154f94a4ef3481de0172d9f25768166134"

var reHost = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)

type Config struct {
	Listen         string   `json:"listen"`          // ex.: "127.0.0.1:8080" ou "IP_DA_VPN:8080"
	Timezone       string   `json:"timezone"`        // ex.: "America/Fortaleza"
	DataDir        string   `json:"data_dir"`        // onde fica o SQLite
	DockerBin      string   `json:"docker_bin"`      // ex.: "/usr/bin/docker"
	MaxRunMinutes  int      `json:"max_run_minutes"` // timeout de cada execução
	SecureCookie   bool     `json:"secure_cookie"`   // true quando o painel estiver atrás de HTTPS
	TrustedProxies []string `json:"trusted_proxies"` // IPs ou redes (10.0.0.0/8) do proxy reverso
	SessionSecret  string   `json:"session_secret"`  // gere com: hub-backup gen-secret
	SecretKey      string   `json:"secret_key"`      // chave que criptografa as credenciais dos destinos (gen-secret)
	WebhookURL     string   `json:"webhook_url"`     // opcional: avisa falhas (Slack/Discord/etc.)

	HeartbeatURL string `json:"heartbeat_url"` // opcional: chamado a cada 5 min; um monitor avisa se parar

	Admin struct {
		User         string `json:"user"`
		PasswordHash string `json:"password_hash"` // gere com: hub-backup hash-password
	} `json:"admin"`

	Host        string `json:"host"`          // nome desta máquina: é a pasta dos backups dela na conta
	RcloneImage string `json:"rclone_image"`  // opcional: troca a imagem padrão
	MaxUploadGB int64  `json:"max_upload_gb"` // maior backup aceito de outro servidor, já compactado

	// Configurações de antes dos arquivos comuns traziam o host aqui dentro.
	Old struct {
		Host string `json:"host"`
	} `json:"restic"`

	AgentsPath string `json:"agents_dir"` // opcional: programas do agente; o padrão é data_dir/agents

	Location  *time.Location `json:"-"`
	Container bool           `json:"-"` // rodando pela imagem Docker (ver data.go)
}

func defaults() *Config {
	c := &Config{
		Listen:        "127.0.0.1:8080",
		Timezone:      "America/Fortaleza",
		DataDir:       "/var/lib/hub-backup",
		DockerBin:     "/usr/bin/docker",
		MaxRunMinutes: 180,
		MaxUploadGB:   100,
	}
	c.Admin.User = "admin"
	return c
}

func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("lendo configuração: %w", err)
	}
	c := defaults()
	c.Admin.User = ""
	if err := json.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("configuração inválida: %w", err)
	}
	c.Host = cmp.Or(c.Host, c.Old.Host)
	return c, c.finish()
}

func (c *Config) finish() (err error) {
	c.RcloneImage = cmp.Or(c.RcloneImage, RcloneImage)
	if c.Location, err = time.LoadLocation(c.Timezone); err != nil {
		return fmt.Errorf("timezone inválido %q: %w", c.Timezone, err)
	}

	var errs []error
	if c.Admin.User == "" || c.Admin.PasswordHash == "" && !c.Container { // no container, a senha nasce no primeiro acesso
		errs = append(errs, errors.New("admin.user e admin.password_hash são obrigatórios"))
	}
	if len(c.SessionSecret) < 32 {
		errs = append(errs, errors.New("session_secret precisa ter pelo menos 32 caracteres"))
	}
	if len(c.SecretKey) != 64 {
		errs = append(errs, errors.New("secret_key precisa ter 64 caracteres hexadecimais (gere com: hub-backup gen-secret)"))
	}
	if !reHost.MatchString(c.Host) {
		errs = append(errs, errors.New("host é obrigatório: letras, números, ponto, hífen e sublinhado (ex.: vps-01)"))
	}
	if c.MaxUploadGB < 1 {
		errs = append(errs, errors.New("max_upload_gb precisa ser pelo menos 1"))
	}
	if u, err := url.Parse(c.HeartbeatURL); c.HeartbeatURL != "" && (err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http") {
		errs = append(errs, errors.New("heartbeat_url precisa ser um endereço completo, com https://"))
	}
	for _, p := range c.TrustedProxies {
		if _, err := netip.ParsePrefix(p); err != nil {
			if _, err := netip.ParseAddr(p); err != nil {
				errs = append(errs, fmt.Errorf("trusted_proxies: %q não é um IP nem uma rede", p))
			}
		}
	}
	if !filepath.IsAbs(c.DockerBin) {
		errs = append(errs, errors.New("docker_bin precisa ser caminho absoluto"))
	}
	return errors.Join(errs...)
}

func (c *Config) DBPath() string { return filepath.Join(c.DataDir, "backup.db") }

// TmpDir guarda os env-files temporários com as credenciais (permissão 600, apagados ao fim).
func (c *Config) TmpDir() string { return filepath.Join(c.DataDir, "tmp") }

// AgentsDir guarda os programas do agente, um por tipo de processador (make agent).
func (c *Config) AgentsDir() string { return cmp.Or(c.AgentsPath, filepath.Join(c.DataDir, "agents")) }

// InitialPasswordPath guarda a senha provisória até a primeira troca.
func (c *Config) InitialPasswordPath() string { return filepath.Join(c.DataDir, "senha-inicial") }

func (c *Config) MaxRun() time.Duration { return time.Duration(c.MaxRunMinutes) * time.Minute }
