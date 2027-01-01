package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTheme(t *testing.T) {
	s := accessServer(t)
	for cookie, want := range map[string]string{
		"dark":     `<html lang="pt-BR" data-theme="dark">`,
		"light":    `<html lang="pt-BR" data-theme="light">`,
		"":         `<html lang="pt-BR">`,
		"qualquer": `<html lang="pt-BR">`,
	} {
		r := httptest.NewRequest("GET", "/login", nil)
		r.AddCookie(&http.Cookie{Name: themeCookie, Value: cookie})
		w := httptest.NewRecorder()
		s.loginPage(w, r)
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("tema %q: não achei %s", cookie, want)
		}
	}
}
