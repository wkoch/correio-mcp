//go:build !darwin || !cgo

package credentials

// NewKeychain fails explicitly instead of falling back to plaintext storage.
func NewKeychain() (SecretStore, error) { return nil, ErrUnsupported }
