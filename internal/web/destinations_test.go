package web

import (
	"testing"

	"github.com/railsoncosmo/hub-backup/internal/store"
)

func TestWizardStart(t *testing.T) {
	form := func(kind, token string, ready bool) destForm {
		f := destForm{}
		f.Dest.Kind, f.Dest.Secrets.Token, f.Dest.Initialized = kind, token, ready
		return f
	}
	asked := form(store.DestS3, "", true)
	asked.Step = "guarda"
	other := form(store.DestS3, "", false)
	other.Step = "api" // passo do Google numa conexão S3: ignora
	bad := form(store.DestR2, "", false)
	bad.Errors = map[string]string{"path": "x", "keys": "x"}
	for name, c := range map[string]struct {
		f    destForm
		want string
	}{
		"nova":              {destForm{IsNew: true}, "conta"},
		"falta o Google":    {form(store.DestGDrive, "", false), "google"},
		"falta testar":      {form(store.DestGDrive, "tok", false), "testar"},
		"passo pedido":      {asked, "guarda"},
		"passo de outro":    {other, "testar"},
		"primeiro com erro": {bad, "r2-chaves"},
	} {
		if got := c.f.Start(); got != c.want {
			t.Errorf("%s: abriu em %q, quero %q", name, got, c.want)
		}
	}
	if n := len(form(store.DestGDrive, "", false).Steps()); n != 8 {
		t.Errorf("Google Drive tem %d passos, quero 8", n)
	}
}
