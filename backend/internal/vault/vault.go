// Package vault implements envelope encryption for environment secrets.
//
// Every environment owns a data-encryption key (DEK) wrapped by the master
// key (KEK) held only in process memory. Secrets are encrypted under their
// environment's DEK with AES-256-GCM and a fresh nonce per value; the AAD binds
// a ciphertext to its environment and secret name so a value cannot be moved
// to another slot. Destroying an environment's wrapped DEK makes every secret
// of that environment unrecoverable (crypto-shredding).
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
)

const (
	nonceSize = 12
	keySize   = 32
)

// ErrNoKey is returned when the vault has no KEK for the requested version.
var ErrNoKey = errors.New("vault: no master key for this version")

// Vault wraps and unwraps environment keys and encrypts secret values.
type Vault struct {
	keks map[int][]byte // version -> KEK
	cur  int
}

// New builds a vault from the current KEK (stamped `version`) and an
// optional previous one (version-1) used only to unwrap DEKs during a KEK
// rotation.
func New(current, previous []byte, version int) (*Vault, error) {
	if len(current) != keySize {
		return nil, errors.New("vault: master key must be 32 bytes")
	}
	if version < 1 {
		version = 1
	}
	v := &Vault{keks: map[int][]byte{version: current}, cur: version}
	if previous != nil {
		if len(previous) != keySize {
			return nil, errors.New("vault: previous master key must be 32 bytes")
		}
		v.keks[version-1] = previous
	}
	return v, nil
}

// Version is the key version stamped on newly wrapped DEKs.
func (v *Vault) Version() int { return v.cur }

// NewDEK generates a fresh environment key and returns it wrapped under the
// current KEK together with the key version.
func (v *Vault) NewDEK(envID string) (wrapped []byte, version int, err error) {
	dek := make([]byte, keySize)
	if _, err := rand.Read(dek); err != nil {
		return nil, 0, err
	}
	wrapped, err = seal(v.keks[v.cur], dek, []byte("dek:"+envID))
	if err != nil {
		return nil, 0, err
	}
	return wrapped, v.cur, nil
}

// UnwrapDEK recovers an environment key from its wrapped form.
func (v *Vault) UnwrapDEK(envID string, wrapped []byte, version int) ([]byte, error) {
	kek, ok := v.keks[version]
	if !ok {
		return nil, ErrNoKey
	}
	return open(kek, wrapped, []byte("dek:"+envID))
}

// Rewrap re-encrypts a wrapped DEK under the current KEK (KEK rotation).
func (v *Vault) Rewrap(envID string, wrapped []byte, version int) ([]byte, int, error) {
	dek, err := v.UnwrapDEK(envID, wrapped, version)
	if err != nil {
		return nil, 0, err
	}
	defer Zero(dek)
	out, err := seal(v.keks[v.cur], dek, []byte("dek:"+envID))
	return out, v.cur, err
}

// EncryptSecret encrypts a secret value under an environment DEK.
func EncryptSecret(dek []byte, envID, name string, value []byte) ([]byte, error) {
	return seal(dek, value, aad(envID, name))
}

// DecryptSecret decrypts a secret value under an environment DEK. Callers
// must Zero the returned slice as soon as the value has been used.
func DecryptSecret(dek []byte, envID, name string, ciphertext []byte) ([]byte, error) {
	return open(dek, ciphertext, aad(envID, name))
}

// Zero overwrites a byte slice so a secret does not linger in memory.
func Zero(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

func aad(envID, name string) []byte { return []byte("secret:" + envID + ":" + name) }

// seal returns nonce || ciphertext.
func seal(key, plaintext, additional []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := make([]byte, 0, nonceSize+len(plaintext)+gcm.Overhead())
	out = append(out, nonce...)
	return gcm.Seal(out, nonce, plaintext, additional), nil
}

func open(key, blob, additional []byte) ([]byte, error) {
	if len(blob) < nonceSize {
		return nil, errors.New("vault: ciphertext too short")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	pt, err := gcm.Open(nil, blob[:nonceSize], blob[nonceSize:], additional)
	if err != nil {
		return nil, fmt.Errorf("vault: decrypt: %w", err)
	}
	return pt, nil
}
