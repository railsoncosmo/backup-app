// Package secret criptografa os segredos dos destinos (chaves de acesso,
// token do Google) antes de irem para o SQLite.
//
// AES-256-GCM com a chave mestra do config.json (secret_key). Sem essa chave
// o banco não revela os segredos — guarde-a junto com o backup do config.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
)

type Box struct{ aead cipher.AEAD }

// New recebe a chave em hexadecimal (64 caracteres = 32 bytes).
func New(hexKey string) (*Box, error) {
	key, err := hex.DecodeString(hexKey)
	if err != nil || len(key) != 32 {
		return nil, errors.New("secret_key precisa ter 64 caracteres hexadecimais (gere com: hub-backup gen-secret)")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

// Seal devolve nonce || texto cifrado. Texto vazio vira nil.
func (b *Box) Seal(plain []byte) ([]byte, error) {
	if len(plain) == 0 {
		return nil, nil
	}
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return b.aead.Seal(nonce, nonce, plain, nil), nil
}

func (b *Box) Open(sealed []byte) ([]byte, error) {
	if len(sealed) == 0 {
		return nil, nil
	}
	n := b.aead.NonceSize()
	if len(sealed) < n {
		return nil, errors.New("segredo corrompido")
	}
	plain, err := b.aead.Open(nil, sealed[:n], sealed[n:], nil)
	if err != nil {
		return nil, fmt.Errorf("não foi possível abrir o segredo (secret_key trocada?): %w", err)
	}
	return plain, nil
}
