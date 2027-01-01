package web

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

// Sem proxy configurado, nem quem chega pela própria máquina escolhe o endereço.
func TestEnderecoForjadoNaoFuraOLimite(t *testing.T) {
	s := accessServer(t)
	s.Cfg.TrustedProxies = nil
	base := serve(t, s)
	for i := range 6 {
		code, _ := newBrowser(t, base, fmt.Sprintf("203.0.113.%d", i)).login("errada")
		if want := map[bool]int{true: 401, false: 429}[i < 5]; code != want {
			t.Errorf("tentativa %d: %d, quero %d", i, code, want)
		}
	}
}

func TestTetoGeralDeSenhas(t *testing.T) {
	s := accessServer(t)
	s.access.all.Max = 3
	base := serve(t, s)
	for i := range 4 {
		code, _ := newBrowser(t, base, fmt.Sprintf("203.0.113.%d", i)).login("errada")
		if want := map[bool]int{true: 401, false: 429}[i < 3]; code != want {
			t.Errorf("tentativa %d: %d, quero %d", i, code, want)
		}
	}
}

// zeros conta quanto o servidor aceitou ler.
type zeros struct{ n int }

func (z *zeros) Read(p []byte) (int, error) {
	if z.n > 64<<20 {
		return 0, io.EOF
	}
	z.n += len(p)
	return len(p), nil
}

func TestPedidoGiganteNoLogin(t *testing.T) {
	base := serve(t, accessServer(t))
	body := &zeros{}
	head := "--x\r\nContent-Disposition: form-data; name=\"f\"; filename=\"f\"\r\n\r\n"
	req, _ := http.NewRequest("POST", base+"/login", io.MultiReader(strings.NewReader(head), body))
	req.Header.Set("Origin", base)
	req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	if res, err := http.DefaultClient.Do(req); err == nil {
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Error(res.StatusCode)
		}
	}
	if body.n > 16<<20 { // o resto são buffers de rede
		t.Errorf("leu %d bytes", body.n)
	}
}
