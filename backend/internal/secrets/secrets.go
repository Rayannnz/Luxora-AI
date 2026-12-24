// Package secrets encrypts the values that must not sit in the database in the clear:
// OAuth tokens and AI keys (PRD FR-13).
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
)

// Box encrypts and decrypts with one master key.
//
// ponytail: one master key from the environment. Move to a key service (KMS) and key
// rotation when the hosted version holds more than one firm's tokens.
type Box struct{ aead cipher.AEAD }

// New takes a 32-byte key.
func New(key []byte) (*Box, error) {
	if len(key) != 32 {
		return nil, errors.New("secrets: the key must be 32 bytes")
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

// Seal encrypts plaintext. The binding names what the value is and whose it is, for example
// "firm:<id>:ai_key". Open must be given the same binding, so a value copied to another
// firm's row, or to another column, does not decrypt.
func (b *Box) Seal(plaintext []byte, binding string) ([]byte, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("secrets: %w", err)
	}
	return b.aead.Seal(nonce, nonce, plaintext, []byte(binding)), nil
}

// Open decrypts what Seal produced with the same binding.
func (b *Box) Open(sealed []byte, binding string) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < n {
		return nil, errors.New("secrets: value is too short to be valid")
	}
	plaintext, err := b.aead.Open(nil, sealed[:n], sealed[n:], []byte(binding))
	if err != nil {
		return nil, errors.New("secrets: cannot decrypt (wrong key, wrong binding, or damaged value)")
	}
	return plaintext, nil
}
