// Package dest transforma um destino cadastrado no painel (AWS S3,
// Cloudflare R2, Google Drive) num vault.Target: endereço da pasta + variáveis
// com as credenciais.
package dest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/railsoncosmo/hub-backup/internal/secret"
	"github.com/railsoncosmo/hub-backup/internal/store"
	"github.com/railsoncosmo/hub-backup/internal/vault"
)

// Settings: o que não é segredo (fica legível no banco e aparece no painel).
type Settings struct {
	Bucket    string `json:"bucket,omitempty"`     // S3 e R2
	Region    string `json:"region,omitempty"`     // S3 (ex.: sa-east-1)
	AccountID string `json:"account_id,omitempty"` // R2: ID da conta Cloudflare
	Path      string `json:"path,omitempty"`       // pasta dentro do bucket / do Drive
}

// Secrets: criptografados no banco e nunca reexibidos no painel.
type Secrets struct {
	AccessKeyID     string `json:"access_key_id,omitempty"`     // S3 e R2
	SecretAccessKey string `json:"secret_access_key,omitempty"` // S3 e R2
	ClientID        string `json:"client_id,omitempty"`         // Drive: OAuth client
	ClientSecret    string `json:"client_secret,omitempty"`     // Drive: OAuth client
	Token           string `json:"token,omitempty"`             // Drive: token do rclone (JSON), vem do "Conectar com Google"
	ResticPassword  string `json:"restic_password,omitempty"`   // senhas de conexões antigas: abrem os backups do
	OldPassword     string `json:"old_password,omitempty"`      // formato anterior (ver show-password)
}

var KindLabels = map[string]string{store.DestS3: "AWS S3", store.DestR2: "Cloudflare R2", store.DestGDrive: "Google Drive"}

var (
	reBucket  = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	reRegion  = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-\d$`)
	reAccount = regexp.MustCompile(`^[a-f0-9]{32}$`)
	rePath    = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`)
)

// Validate confere os campos e devolve erros por campo (para o formulário).
// requireSecrets: ao criar, as credenciais são obrigatórias; ao editar, vazio = manter.
func Validate(kind string, s Settings, sec Secrets, requireSecrets bool) map[string]string {
	errs := map[string]string{}
	if !rePath.MatchString(s.Path) || strings.Contains(s.Path, "..") {
		errs["path"] = "Use letras, números, ponto, hífen e sublinhado, separados por / (ex.: backups/vps-01)."
	}
	switch kind {
	case store.DestS3, store.DestR2:
		if !reBucket.MatchString(s.Bucket) {
			errs["bucket"] = "Nome de bucket inválido (minúsculas, números, ponto e hífen; 3 a 63 caracteres)."
		}
		if kind == store.DestS3 && !reRegion.MatchString(s.Region) {
			errs["region"] = "Região inválida (ex.: sa-east-1, us-east-1)."
		}
		if kind == store.DestR2 && !reAccount.MatchString(s.AccountID) {
			errs["account_id"] = "O Account ID da Cloudflare tem 32 caracteres hexadecimais."
		}
		if requireSecrets && (sec.AccessKeyID == "" || sec.SecretAccessKey == "") {
			errs["keys"] = "Informe o Access Key ID e o Secret Access Key."
		}
	case store.DestGDrive:
		if requireSecrets && (sec.ClientID == "" || sec.ClientSecret == "") {
			errs["client"] = "Informe o Client ID e o Client Secret do OAuth do Google."
		}
	default:
		errs["kind"] = "Escolha o tipo de conta."
	}
	return errs
}

// Place identifica o lugar: duas conexões no mesmo misturariam os backups.
func Place(kind string, s Settings) string {
	return strings.Join([]string{kind, s.Region, s.AccountID, s.Bucket, s.Path}, "|")
}

// Location é o "onde" legível no painel.
func Location(kind string, s Settings) string {
	switch kind {
	case store.DestS3:
		return fmt.Sprintf("s3://%s/%s (%s)", s.Bucket, s.Path, s.Region)
	case store.DestR2:
		return fmt.Sprintf("r2://%s/%s", s.Bucket, s.Path)
	case store.DestGDrive:
		return "Meu Drive › " + strings.ReplaceAll(s.Path, "/", " › ")
	}
	return ""
}

// Target monta o destino para o rclone, configurado só por variáveis. Erro se faltar
// algo para conectar.
func Target(kind string, s Settings, sec Secrets) (vault.Target, error) {
	switch kind {
	case store.DestS3, store.DestR2:
		env := map[string]string{"RCLONE_CONFIG_BACKUP_TYPE": "s3", "RCLONE_CONFIG_BACKUP_PROVIDER": "AWS",
			"RCLONE_CONFIG_BACKUP_ACCESS_KEY_ID": sec.AccessKeyID, "RCLONE_CONFIG_BACKUP_SECRET_ACCESS_KEY": sec.SecretAccessKey,
			"RCLONE_CONFIG_BACKUP_REGION": s.Region, "RCLONE_CONFIG_BACKUP_NO_CHECK_BUCKET": "true"} // a chave pode não ter acesso ao bucket todo
		if kind == store.DestR2 {
			env["RCLONE_CONFIG_BACKUP_PROVIDER"] = "Cloudflare"
			env["RCLONE_CONFIG_BACKUP_REGION"] = "auto"
			env["RCLONE_CONFIG_BACKUP_ENDPOINT"] = "https://" + s.AccountID + ".r2.cloudflarestorage.com"
		}
		return vault.Target{Root: "backup:" + s.Bucket + "/", Path: s.Path, Env: env}, nil
	case store.DestGDrive:
		if sec.Token == "" {
			return vault.Target{}, errors.New("Google Drive ainda não conectado: abra a conexão e clique em \"Conectar com Google\"")
		}
		// escopo drive.file: o app só enxerga os arquivos que ele mesmo criou
		return vault.Target{Root: "gdrive:", Path: s.Path, Env: map[string]string{"RCLONE_CONFIG_GDRIVE_TYPE": "drive", "RCLONE_CONFIG_GDRIVE_SCOPE": "drive.file",
			"RCLONE_CONFIG_GDRIVE_CLIENT_ID": sec.ClientID, "RCLONE_CONFIG_GDRIVE_CLIENT_SECRET": sec.ClientSecret, "RCLONE_CONFIG_GDRIVE_TOKEN": sec.Token}}, nil
	}
	return vault.Target{}, fmt.Errorf("tipo de conexão desconhecido: %s", kind)
}

// ---------- serviço: junta store + criptografia ----------

type Service struct {
	Store *store.Store
	Box   *secret.Box
}

// Decoded é um destino com settings e segredos já abertos.
type Decoded struct {
	store.Destination
	Settings Settings
	Secrets  Secrets
}

func (d Decoded) Location() string  { return Location(d.Kind, d.Settings) }
func (d Decoded) KindLabel() string { return KindLabels[d.Kind] }
func (d Decoded) Connected() bool   { return d.Kind != store.DestGDrive || d.Secrets.Token != "" }

func (sv *Service) decode(d store.Destination) (Decoded, error) {
	out := Decoded{Destination: d}
	if err := json.Unmarshal([]byte(d.Settings), &out.Settings); err != nil {
		return out, fmt.Errorf("conexão %q: configuração ilegível: %w", d.Name, err)
	}
	plain, err := sv.Box.Open(d.Secrets)
	if err != nil {
		return out, fmt.Errorf("conexão %q: %w", d.Name, err)
	}
	if len(plain) > 0 {
		if err := json.Unmarshal(plain, &out.Secrets); err != nil {
			return out, fmt.Errorf("conexão %q: segredos ilegíveis: %w", d.Name, err)
		}
	}
	return out, nil
}

func (sv *Service) Get(ctx context.Context, id int64) (Decoded, error) {
	d, err := sv.Store.GetDestination(ctx, id)
	if err != nil {
		return Decoded{}, err
	}
	return sv.decode(d)
}

func (sv *Service) List(ctx context.Context) ([]Decoded, error) {
	ds, err := sv.Store.ListDestinations(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Decoded, 0, len(ds))
	for _, d := range ds {
		dd, err := sv.decode(d)
		if err != nil {
			return nil, err
		}
		out = append(out, dd)
	}
	return out, nil
}

// Save grava (criptografando os segredos). Não mexe em Initialized: quem
// decide se a localização mudou é o chamador.
func (sv *Service) Save(ctx context.Context, d *Decoded) error {
	settings, err := json.Marshal(d.Settings)
	if err != nil {
		return err
	}
	secrets, err := json.Marshal(d.Secrets)
	if err != nil {
		return err
	}
	sealed, err := sv.Box.Seal(secrets)
	if err != nil {
		return err
	}
	d.Destination.Settings, d.Destination.Secrets = string(settings), sealed
	return sv.Store.SaveDestination(ctx, &d.Destination)
}

// TargetFor resolve o destino de um job.
func (sv *Service) TargetFor(ctx context.Context, id int64) (vault.Target, string, error) {
	if id == 0 {
		return vault.Target{}, "", errors.New("job sem conexão: edite o job e escolha para onde enviar o backup")
	}
	d, err := sv.Get(ctx, id)
	if err != nil {
		return vault.Target{}, "", err
	}
	t, err := Target(d.Kind, d.Settings, d.Secrets)
	return t, d.Name, err
}
