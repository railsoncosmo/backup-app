package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Verificação em duas etapas: TOTP (RFC 6238) com SHA-1, 6 dígitos e 30 s, que é
// o que os aplicativos autenticadores aceitam.

const totpPeriod = 30

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func NewTOTPSecret() string {
	b := make([]byte, 20)
	_, _ = rand.Read(b)
	return b32.EncodeToString(b)
}

// TOTPURL é o conteúdo do QR code lido pelo aplicativo.
func TOTPURL(secret, issuer, user string) string {
	v := url.Values{"secret": {secret}, "issuer": {issuer}}
	return "otpauth://totp/" + url.PathEscape(issuer+":"+user) + "?" + strings.ReplaceAll(v.Encode(), "+", "%20")
}

// CheckTOTP aceita o código atual e os vizinhos (relógio adiantado ou atrasado em
// até 30 s). Devolve o passo usado, para o mesmo código não valer duas vezes.
func CheckTOTP(secret, code string, now time.Time) (step int64, ok bool) {
	key, err := b32.DecodeString(secret)
	if err != nil || len(key) == 0 || len(code) != 6 {
		return 0, false
	}
	cur := now.Unix() / totpPeriod
	for s := cur - 1; s <= cur+1; s++ {
		if subtle.ConstantTimeCompare([]byte(totp(key, s)), []byte(code)) == 1 {
			step, ok = s, true
		}
	}
	return step, ok
}

// TOTPCode calcula o código de um instante.
func TOTPCode(secret string, t time.Time) string {
	key, _ := b32.DecodeString(secret)
	return totp(key, t.Unix()/totpPeriod)
}

func totp(key []byte, step int64) string {
	m := hmac.New(sha1.New, key)
	_ = binary.Write(m, binary.BigEndian, step)
	h := m.Sum(nil)
	o := h[len(h)-1] & 0x0f
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(h[o:])&0x7fffffff)%1_000_000)
}

// NewRecoveryCodes gera códigos de uso único para quem perder o celular.
func NewRecoveryCodes(n int) []string {
	out := make([]string, n)
	for i := range out {
		b := make([]byte, 10)
		_, _ = rand.Read(b)
		c := strings.ToLower(b32.EncodeToString(b)) // 16 caracteres, 80 bits
		out[i] = c[:4] + "-" + c[4:8] + "-" + c[8:12] + "-" + c[12:]
	}
	return out
}

// NormalizeCode tira espaços e traços: "123 456" e "ABCD-…" valem.
func NormalizeCode(s string) string {
	return strings.ToLower(strings.NewReplacer(" ", "", "-", "", "\t", "").Replace(s))
}

// NewToken gera o segredo de uma sessão.
func NewToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return b64.EncodeToString(b)
}

// Digest é o que vai para o banco no lugar de tokens e códigos de recuperação.
// SHA-256 simples basta: são valores aleatórios longos, não senhas.
func Digest(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
