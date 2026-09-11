// Package mail defines protocol-independent message identities and validation.
package mail

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var accountIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

// ValidateAccountID checks the stable identifier shared by profiles and Keychain.
func ValidateAccountID(id string) error {
	if !accountIDPattern.MatchString(id) {
		return errors.New("invalid account id: use 1–64 ASCII letters, digits, underscores or hyphens, starting with a letter or digit")
	}
	return nil
}

// Reference identifies a message only within a specific mailbox generation.
// Message-ID is deliberately excluded: it is not an IMAP identity.
type Reference struct {
	AccountID   string `json:"account_id"`
	Folder      string `json:"folder"`
	UIDValidity uint32 `json:"uid_validity"`
	UID         uint32 `json:"uid"`
}

func (r Reference) Validate() error {
	if err := ValidateAccountID(r.AccountID); err != nil {
		return err
	}
	if strings.TrimSpace(r.Folder) == "" || !utf8.ValidString(r.Folder) || strings.ContainsFunc(r.Folder, unicode.IsControl) {
		return errors.New("invalid folder name")
	}
	if r.UIDValidity == 0 {
		return errors.New("uid_validity must be nonzero")
	}
	if r.UID == 0 {
		return errors.New("uid must be nonzero")
	}
	return nil
}
