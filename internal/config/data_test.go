package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDadosNoPrimeiroUso(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if _, err := LoadData(dir, nil); err != ErrNotCreated {
		t.Fatalf("um comando avulso não pode criar chaves: %v", err)
	}
	name := ""
	host := func() string { return name }
	a, err := LoadData(dir, host) // o Docker ainda não respondeu
	if err != nil || a.Host != "servidor" || len(a.SecretKey) != 64 || a.SecretKey == a.SessionSecret || a.Admin.User != "admin" {
		t.Fatalf("%+v %v", a, err)
	}
	if st, _ := os.Stat(filepath.Join(dir, FileName)); st.Mode().Perm() != 0o600 {
		t.Error("as chaves podem ser lidas por outros:", st.Mode())
	}
	name = "minha vps.local/1"
	b, _ := LoadData(dir, host)
	name = "outro-nome"
	c, _ := LoadData(dir, host)
	if b.Host != "minha-vps.local-1" || c.Host != b.Host || c.SecretKey != a.SecretKey || c.SessionSecret != a.SessionSecret {
		t.Errorf("o nome ou as chaves mudaram: %q %q", b.Host, c.Host)
	}

	t.Setenv("BACKUP_HOST", "vps-9")
	t.Setenv("TZ", "UTC")
	t.Setenv("BACKUP_TRUSTED_PROXIES", "10.0.0.2, 172.18.0.0/16")
	if d, err := LoadData(dir, host); err != nil || d.Host != "vps-9" || d.Timezone != "UTC" || len(d.TrustedProxies) != 2 {
		t.Errorf("%+v %v", d, err)
	}
	t.Setenv("BACKUP_TRUSTED_PROXIES", "proxy")
	if _, err := LoadData(dir, host); err == nil {
		t.Error("aceitou um proxy inválido")
	}
	t.Setenv("BACKUP_TRUSTED_PROXIES", "")

	// chaves perdidas com o banco ainda lá: não inventa outras
	os.WriteFile(filepath.Join(dir, "backup.db"), nil, 0o600)
	os.Remove(filepath.Join(dir, FileName))
	if _, err := LoadData(dir, host); err == nil || !strings.Contains(err.Error(), "sumiu") {
		t.Errorf("criou chaves novas para um banco antigo: %v", err)
	}
}

func TestArquivoComumAindaExigeSenha(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.json")
	os.WriteFile(p, []byte(`{"host":"a","session_secret":"`+strings.Repeat("a", 64)+`","secret_key":"`+strings.Repeat("b", 64)+`"}`), 0o600)
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "password_hash") {
		t.Error(err)
	}
}
