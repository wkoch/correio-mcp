//go:build darwin && cgo && keychain_integration

package credentials

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"testing"
)

// Run locally with explicit opt-in; this test can trigger a macOS dialog.
// It never reads an existing account or accepts a user password.
func TestRealKeychainTemporaryItem(t *testing.T) {
	if os.Getenv("CORREIO_KEYCHAIN_TEST") != "1" {
		t.Skip("set CORREIO_KEYCHAIN_TEST=1 to allow a temporary Keychain item")
	}
	suffix := make([]byte, 16)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal("cannot generate temporary identifier")
	}
	id := "test-" + hex.EncodeToString(suffix)
	s, err := NewKeychain()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(id); !errors.Is(err, ErrNotFound) {
		t.Fatal("temporary identifier not confirmed absent; aborting")
	}
	t.Cleanup(func() {
		if err := s.Delete(id); err != nil {
			t.Errorf("temporary item cleanup failed (%s): %v", id, err)
		}
	})
	secret := make([]byte, 32)
	defer clear(secret)
	if _, err := rand.Read(secret); err != nil {
		t.Fatal("cannot generate synthetic secret")
	}
	if err := s.Set(id, secret); err != nil {
		t.Fatal(err)
	}
	assertSecret := func() {
		t.Helper()
		got, err := s.Get(id)
		defer clear(got)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(secret) {
			t.Fatal("stored synthetic secret differs")
		}
	}
	assertSecret()
	if _, err := rand.Read(secret); err != nil {
		t.Fatal("cannot generate updated synthetic secret")
	}
	if err := s.Set(id, secret); err != nil {
		t.Fatal(err)
	}
	assertSecret()
	if err := s.Delete(id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(id); !errors.Is(err, ErrNotFound) {
		t.Fatal("temporary item remains after removal")
	}
}
