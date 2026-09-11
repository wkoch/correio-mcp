//go:build !darwin || !cgo

package credentials

import (
	"errors"
	"testing"
)

func TestUnsupportedPlatformDoesNotStoreSecrets(t *testing.T) {
	store, err := NewKeychain()
	if store != nil || !errors.Is(err, ErrUnsupported) {
		t.Fatal("expected explicit unsupported error")
	}
}
