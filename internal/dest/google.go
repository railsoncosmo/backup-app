package dest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// OAuth do Google ("Conectar com Google"). O token resultante é gravado no
// formato que o rclone espera em RCLONE_CONFIG_GDRIVE_TOKEN; o rclone renova
// o access token sozinho usando o refresh token.

const (
	googleAuthURL  = "https://accounts.google.com/o/oauth2/v2/auth"
	googleTokenURL = "https://oauth2.googleapis.com/token"
	driveScope     = "https://www.googleapis.com/auth/drive.file"
)

// GoogleAuthURL é para onde o navegador vai para o usuário autorizar.
// access_type=offline + prompt=consent garantem o refresh token.
func GoogleAuthURL(clientID, redirectURI, state string) string {
	q := url.Values{
		"client_id":     {clientID},
		"redirect_uri":  {redirectURI},
		"response_type": {"code"},
		"scope":         {driveScope},
		"access_type":   {"offline"},
		"prompt":        {"consent"},
		"state":         {state},
	}
	return googleAuthURL + "?" + q.Encode()
}

// rcloneToken é o formato de token do rclone (oauth2.Token do Go).
type rcloneToken struct {
	AccessToken  string    `json:"access_token"`
	TokenType    string    `json:"token_type"`
	RefreshToken string    `json:"refresh_token"`
	Expiry       time.Time `json:"expiry"`
}

// GoogleExchange troca o código de autorização pelo token (JSON do rclone).
func GoogleExchange(ctx context.Context, clientID, clientSecret, redirectURI, code string) (string, error) {
	form := url.Values{
		"code":          {code},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
		"redirect_uri":  {redirectURI},
		"grant_type":    {"authorization_code"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, googleTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("falando com o Google: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var r struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
		Error        string `json:"error"`
		ErrorDesc    string `json:"error_description"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return "", fmt.Errorf("resposta inesperada do Google (%d)", resp.StatusCode)
	}
	if r.Error != "" || resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("o Google recusou a autorização: %s %s", r.Error, r.ErrorDesc)
	}
	if r.RefreshToken == "" {
		return "", fmt.Errorf("o Google não devolveu o refresh token; remova o acesso do app em myaccount.google.com/permissions e conecte de novo")
	}
	tok, err := json.Marshal(rcloneToken{AccessToken: r.AccessToken, TokenType: r.TokenType, RefreshToken: r.RefreshToken,
		Expiry: time.Now().Add(time.Duration(r.ExpiresIn) * time.Second)})
	return string(tok), err
}
