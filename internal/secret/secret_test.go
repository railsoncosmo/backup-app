package secret

import (
	"bytes"
	"strings"
	"testing"
)

const k1 = "0000000000000000000000000000000000000000000000000000000000000001"
const k2 = "0000000000000000000000000000000000000000000000000000000000000002"

func TestSealOpen(t *testing.T) {
	b, err := New(k1)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := b.Seal([]byte("AKIA-segredo"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("AKIA")) {
		t.Fatal("texto puro aparece no resultado")
	}
	plain, err := b.Open(sealed)
	if err != nil || string(plain) != "AKIA-segredo" {
		t.Fatalf("Open = %q, %v", plain, err)
	}
	other, _ := New(k2)
	if _, err := other.Open(sealed); err == nil || !strings.Contains(err.Error(), "secret_key") {
		t.Fatalf("chave errada deveria falhar com aviso, veio %v", err)
	}
}

func TestChaveInvalida(t *testing.T) {
	for _, k := range []string{"", "abc", strings.Repeat("z", 64)} {
		if _, err := New(k); err == nil {
			t.Errorf("New(%q) deveria falhar", k)
		}
	}
}
