package vault

import (
	"bytes"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	kek := bytes.Repeat([]byte{7}, 32)
	v, err := New(kek, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	wrapped, ver, err := v.NewDEK("env-1")
	if err != nil {
		t.Fatal(err)
	}
	dek, err := v.UnwrapDEK("env-1", wrapped, ver)
	if err != nil {
		t.Fatal(err)
	}
	ct, err := EncryptSecret(dek, "env-1", "GITHUB_TOKEN", []byte("ghp_secret"))
	if err != nil {
		t.Fatal(err)
	}
	pt, err := DecryptSecret(dek, "env-1", "GITHUB_TOKEN", ct)
	if err != nil {
		t.Fatal(err)
	}
	if string(pt) != "ghp_secret" {
		t.Fatalf("got %q", pt)
	}
	// AAD binds the ciphertext to its slot.
	if _, err := DecryptSecret(dek, "env-1", "OTHER", ct); err == nil {
		t.Fatal("expected AAD mismatch")
	}
	// A DEK from another environment cannot be unwrapped under the wrong id.
	if _, err := v.UnwrapDEK("env-2", wrapped, ver); err == nil {
		t.Fatal("expected unwrap failure for foreign env id")
	}
}

func TestRewrapWithPrevious(t *testing.T) {
	old := bytes.Repeat([]byte{1}, 32)
	v1, _ := New(old, nil, 1)
	wrapped, ver, err := v1.NewDEK("env")
	if err != nil {
		t.Fatal(err)
	}
	dek1, _ := v1.UnwrapDEK("env", wrapped, ver)

	// Rotation: the new KEK is version 2, the old one stays readable as 1.
	v2, _ := New(bytes.Repeat([]byte{2}, 32), old, 2)
	rew, nver, err := v2.Rewrap("env", wrapped, ver)
	if err != nil {
		t.Fatal(err)
	}
	if nver != 2 {
		t.Fatalf("version %d", nver)
	}
	dek2, err := v2.UnwrapDEK("env", rew, nver)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(dek1, dek2) {
		t.Fatal("rewrapped DEK differs")
	}
	// Once the previous key is dropped, old wraps stop working.
	v3, _ := New(bytes.Repeat([]byte{2}, 32), nil, 2)
	if _, err := v3.UnwrapDEK("env", wrapped, ver); err == nil {
		t.Fatal("expected ErrNoKey without the previous KEK")
	}
	if _, err := v3.UnwrapDEK("env", rew, nver); err != nil {
		t.Fatal(err)
	}
}
