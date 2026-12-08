package vault

import (
	"crypto/hmac"
	"crypto/sha256"
)

// Derive returns 32 bytes derived from the current master key for a
// purpose and an id (HMAC-SHA256): a value the server can compute again
// whenever it needs it, so it is never stored. The previous key derives
// different bytes; callers compare what they derive with what they stored
// (a hash) and mint a new value after a key rotation.
func (v *Vault) Derive(purpose, id string) []byte {
	mac := hmac.New(sha256.New, v.keks[v.cur])
	mac.Write([]byte("derive:" + purpose + "\x00" + id))
	return mac.Sum(nil)
}
