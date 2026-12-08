package vault

// SealSystem encrypts a system-level secret (TOTP seeds, OAuth client
// secrets, gateway refresh material) directly under the current master key.
func (v *Vault) SealSystem(purpose string, plaintext []byte) ([]byte, error) {
	return seal(v.keks[v.cur], plaintext, []byte("system:"+purpose))
}

// OpenSystem decrypts a value sealed with SealSystem. It tries the current
// key first, then the previous one during a rotation.
func (v *Vault) OpenSystem(purpose string, blob []byte) ([]byte, error) {
	pt, err := open(v.keks[v.cur], blob, []byte("system:"+purpose))
	if err == nil {
		return pt, nil
	}
	if prev, ok := v.keks[v.cur-1]; ok {
		return open(prev, blob, []byte("system:"+purpose))
	}
	return nil, err
}
