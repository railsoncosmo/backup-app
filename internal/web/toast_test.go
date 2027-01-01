package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// O resultado de uma ação aparece num toast, uma vez só, com o tom certo.
func TestToast(t *testing.T) {
	s := accessServer(t)
	for msg, want := range map[string]string{
		"✔ Senha alterada.": `<div class="toast toast-ok" role="status"><span class="toast-text">Senha alterada.</span>`,
		"Conexão salva.":    `toast-ok" role="status"><span class="toast-text">Conexão salva.`,
		"⚠ Falhou <b>":      `toast-bad" role="alert"><span class="toast-text">Falhou &lt;b&gt;`,
		"! Já terminou.":    `toast-warn" role="status"><span class="toast-text">Já terminou.`,
	} {
		set := httptest.NewRecorder()
		setFlash(set, msg)
		r := httptest.NewRequest("GET", "/login", nil)
		r.AddCookie(set.Result().Cookies()[0])
		w := httptest.NewRecorder()
		s.render(w, r, "login", page{Data: loginData{}})
		body := w.Body.String()
		if !strings.Contains(body, want) || strings.Contains(body, `class="alert`) {
			t.Errorf("%s: %s", msg, body)
		}
		if c := w.Result().Cookies(); len(c) != 1 || c[0].MaxAge != -1 {
			t.Errorf("%s: o aviso apareceria de novo: %v", msg, c)
		}
		live := httptest.NewRecorder()
		r.Header.Set("X-Live", "1")
		s.render(live, r, "login", page{Data: loginData{}})
		if len(live.Result().Cookies()) != 0 || strings.Contains(live.Body.String(), "toast-text") {
			t.Errorf("%s: a atualização ao vivo consumiu o aviso", msg)
		}
	}
}

func TestFormularioInvalidoAvisaPorToast(t *testing.T) {
	s := accessServer(t)
	base := serve(t, s)
	cookie := sessionCookie + "=" + testSession(t, s)
	for _, c := range []struct {
		path string
		form url.Values
		bad  bool
	}{
		{"/connections", url.Values{"kind": {"s3"}}, true},
		{"/profile/telegram/bot", url.Values{"token": {"errado"}}, true},
		{"/profile/2fa/start", nil, false},
		{"/profile/2fa/enable", url.Values{"code": {"000000"}, "password": {"errada"}}, true},
	} {
		req, _ := http.NewRequest("POST", base+c.path, strings.NewReader(c.form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", base)
		req.Header.Set("Cookie", cookie)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b := new(strings.Builder)
		_ = resp.Write(b)
		resp.Body.Close()
		if strings.Contains(b.String(), `toast-bad" role="alert"`) != c.bad {
			t.Errorf("%s: toast de erro devia ser %v (%d)", c.path, c.bad, resp.StatusCode)
		}
	}
}
