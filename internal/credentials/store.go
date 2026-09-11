// Package credentials stores secrets separately from account configuration.
package credentials

import (
	"errors"
	"github.com/wkoch/correio-mcp/internal/mail"
)

const Service = "correio-mcp"
const MaxSecretBytes = 64 * 1024

var (
	ErrNotFound            = errors.New("credential not found")
	ErrAccessDenied        = errors.New("keychain access denied")
	ErrInteractionRequired = errors.New("keychain locked or user interaction required")
	ErrUnavailable         = errors.New("keychain unavailable")
	ErrCanceled            = errors.New("keychain dialog canceled")
	ErrKeychain            = errors.New("keychain operation failed")
	ErrInvalidSecret       = errors.New("secret must contain between 1 and 65536 bytes")
	ErrUnsupported         = errors.New("keychain requires macOS with cgo enabled")
)

// SecretStore never logs secrets. Get returns a caller-owned buffer; callers
// should clear it after use. Set copies synchronously and does not retain input.
// Native calls can show system dialogs and cannot be canceled by a Go context.
type SecretStore interface {
	Get(accountID string) ([]byte, error)
	Set(accountID string, secret []byte) error
	Delete(accountID string) error
}

type backend interface {
	get(string) ([]byte, int32)
	set(string, []byte) int32
	remove(string) int32
}

type keychainStore struct{ backend backend }

func (s *keychainStore) Get(id string) ([]byte, error) {
	if err := mail.ValidateAccountID(id); err != nil {
		return nil, err
	}
	secret, status := s.backend.get(id)
	if err := statusError(status); err != nil {
		clear(secret)
		return nil, err
	}
	return secret, nil
}
func (s *keychainStore) Set(id string, secret []byte) error {
	if err := mail.ValidateAccountID(id); err != nil {
		return err
	}
	if len(secret) == 0 || len(secret) > MaxSecretBytes {
		return ErrInvalidSecret
	}
	return statusError(s.backend.set(id, secret))
}
func (s *keychainStore) Delete(id string) error {
	if err := mail.ValidateAccountID(id); err != nil {
		return err
	}
	err := statusError(s.backend.remove(id))
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}
func statusError(status int32) error {
	switch status {
	case 0:
		return nil
	case -25300:
		return ErrNotFound
	case -25293:
		return ErrAccessDenied
	case -25308:
		return ErrInteractionRequired
	case -25291:
		return ErrUnavailable
	case -128:
		return ErrCanceled
	default:
		return ErrKeychain
	}
}
