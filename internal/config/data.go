package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Modo container: tudo fica numa pasta só (o volume), e o arquivo com as chaves é
// criado na primeira vez. Os ajustes vêm de variáveis de ambiente.

// FileName guarda as chaves dentro da pasta de dados.
const FileName = "config.json"

var ErrNotCreated = errors.New("o painel ainda não foi iniciado nesta pasta")

type dataFile struct {
	Host          string `json:"host,omitempty"`
	SessionSecret string `json:"session_secret"`
	SecretKey     string `json:"secret_key"`
}

// LoadData lê a configuração de dir. Com hostName, cria as chaves se for a primeira
// vez; ela sugere o nome desta máquina, ou "" se ainda não dá para saber.
func LoadData(dir string, hostName func() string) (*Config, error) {
	path := filepath.Join(dir, FileName)
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist) && hostName == nil:
		return nil, ErrNotCreated
	case errors.Is(err, fs.ErrNotExist):
		// Chaves novas não abririam as credenciais guardadas com as antigas.
		if _, err := os.Stat(filepath.Join(dir, "backup.db")); err == nil {
			return nil, fmt.Errorf("%s sumiu, mas o banco do painel existe. Recupere o arquivo de uma cópia: sem as chaves dele, as credenciais das conexões não abrem", path)
		}
		if b, err = json.Marshal(dataFile{SessionSecret: newKey(), SecretKey: newKey()}); err != nil {
			return nil, err
		}
		if err := writePrivate(path, b); err != nil {
			return nil, fmt.Errorf("criando %s: %w", path, err)
		}
	case err != nil:
		return nil, fmt.Errorf("lendo configuração: %w", err)
	}

	c := defaults()
	c.Listen, c.DockerBin = "0.0.0.0:8080", "/usr/local/bin/docker"
	if err := json.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("%s inválido: %w", path, err)
	}
	c.DataDir, c.Container = dir, true
	if err := c.fromEnv(); err != nil {
		return nil, err
	}
	if c.Host == "" && hostName != nil {
		// O nome é a pasta dos backups: depois de escolhido, não muda sozinho.
		if c.Host = cleanHost(hostName()); c.Host != "" {
			var f map[string]any
			if err := json.Unmarshal(b, &f); err != nil {
				return nil, err
			}
			f["host"] = c.Host
			b, _ = json.Marshal(f)
			if err := writePrivate(path, b); err != nil {
				return nil, fmt.Errorf("gravando %s: %w", path, err)
			}
		}
	}
	if c.Host == "" {
		c.Host = "servidor"
	}
	return c, c.finish()
}

func (c *Config) fromEnv() error {
	for name, field := range map[string]*string{"TZ": &c.Timezone, "BACKUP_HOST": &c.Host, "BACKUP_WEBHOOK_URL": &c.WebhookURL,
		"BACKUP_HEARTBEAT_URL": &c.HeartbeatURL, "BACKUP_AGENTS_DIR": &c.AgentsPath} {
		if v := strings.TrimSpace(os.Getenv(name)); v != "" {
			*field = v
		}
	}
	if v := os.Getenv("BACKUP_TRUSTED_PROXIES"); strings.TrimSpace(v) != "" {
		c.TrustedProxies = strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' })
	}
	if v := strings.TrimSpace(os.Getenv("BACKUP_MAX_UPLOAD_GB")); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return errors.New("BACKUP_MAX_UPLOAD_GB precisa ser um número")
		}
		c.MaxUploadGB = n
	}
	return nil
}

var reNotHost = regexp.MustCompile(`[^a-zA-Z0-9_.-]+`)

func cleanHost(s string) string {
	s = strings.TrimLeft(reNotHost.ReplaceAllString(s, "-"), "-_.")
	return s[:min(len(s), 63)]
}

func newKey() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// writePrivate troca o arquivo de uma vez: uma queda no meio não o deixa pela metade.
func writePrivate(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".novo-*") // já nasce 600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// WritePrivate grava um arquivo que só o usuário do serviço lê.
func WritePrivate(path string, b []byte) error { return writePrivate(path, b) }
