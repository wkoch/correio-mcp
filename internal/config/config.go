// Package config handles non-secret account profiles. Connections must use TLS;
// configuration intentionally has no option to disable certificate verification.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	netmail "net/mail"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/wkoch/correio-mcp/internal/mail"
)

const MaxConfigBytes = 1 << 20

type Account struct {
	DraftsFolder  string   `json:"drafts_folder,omitempty"`
	Aliases       []string `json:"aliases,omitempty"`
	ID            string   `json:"id"`
	Host          string   `json:"host"`
	Port          int      `json:"port"`
	Username      string   `json:"username"`
	Email         string   `json:"email"`
	CredentialRef string   `json:"credential_ref"`
}

func (a Account) Validate() error {
	if err := mail.ValidateAccountID(a.ID); err != nil {
		return err
	}
	if !validHost(a.Host) {
		return errors.New("invalid IMAP host: expected hostname or IP without scheme or port")
	}
	if a.Port < 1 || a.Port > 65535 {
		return errors.New("port must be between 1 and 65535")
	}
	if strings.TrimSpace(a.Username) == "" || !utf8.ValidString(a.Username) || strings.ContainsFunc(a.Username, unicode.IsControl) {
		return errors.New("invalid explicit login username")
	}
	address, err := netmail.ParseAddress(a.Email)
	if err != nil || address.Address != a.Email || address.Name != "" {
		return errors.New("invalid email address: expected address without display name")
	}
	if len(a.Aliases) > 50 {
		return errors.New("too many aliases")
	}
	for _, alias := range a.Aliases {
		v, e := netmail.ParseAddress(alias)
		if e != nil || v.Address != alias || v.Name != "" || strings.ContainsFunc(alias, unicode.IsControl) {
			return errors.New("invalid alias")
		}
	}
	if a.DraftsFolder != "" && (mail.Reference{AccountID: a.ID, Folder: a.DraftsFolder, UIDValidity: 1, UID: 1}).Validate() != nil {
		return errors.New("invalid drafts folder")
	}
	if a.CredentialRef != a.ID {
		return errors.New("credential_ref must equal account id")
	}
	return nil
}

func validHost(host string) bool {
	if net.ParseIP(host) != nil {
		return true
	}
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

type Limits struct {
	PageSize        int `json:"page_size"`
	MaxPageSize     int `json:"max_page_size"`
	BodyBytes       int `json:"body_bytes"`
	MaxMoveMessages int `json:"max_move_messages"`
}

func DefaultLimits() Limits {
	return Limits{PageSize: 50, MaxPageSize: 200, BodyBytes: 64 * 1024, MaxMoveMessages: 200}
}

func (l Limits) Validate() error {
	if l.MaxPageSize < 1 || l.MaxPageSize > 200 || l.PageSize < 1 || l.PageSize > l.MaxPageSize {
		return errors.New("page sizes must satisfy 1 <= page_size <= max_page_size <= 200")
	}
	if l.BodyBytes < 1 || l.BodyBytes > 64*1024 {
		return errors.New("body_bytes must be between 1 and 65536")
	}
	if l.MaxMoveMessages < 1 || l.MaxMoveMessages > 200 {
		return errors.New("max_move_messages must be between 1 and 200")
	}
	return nil
}

type Config struct {
	Accounts []Account `json:"accounts"`
	Limits   Limits    `json:"limits"`
}

func (c Config) Validate() error {
	if len(c.Accounts) == 0 {
		return errors.New("at least one account is required")
	}
	ids := make(map[string]bool, len(c.Accounts))
	for i, a := range c.Accounts {
		if err := a.Validate(); err != nil {
			return fmt.Errorf("account %d: %w", i+1, err)
		}
		if ids[a.ID] {
			return errors.New("duplicate account id")
		}
		ids[a.ID] = true
	}
	return c.Limits.Validate()
}

// Decode accepts one bounded JSON document and rejects unknown fields, including
// passwords. Parse errors are redacted to avoid echoing accidentally supplied secrets.
// Omitted limits inherit defaults; explicit zero or negative values are invalid.
func Decode(r io.Reader) (Config, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxConfigBytes+1))
	if err != nil {
		return Config{}, errors.New("cannot read configuration")
	}
	if len(data) > MaxConfigBytes {
		return Config{}, errors.New("configuration exceeds size limit")
	}
	cfg := Config{Limits: DefaultLimits()}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, errors.New("invalid configuration JSON or unknown field")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return Config{}, errors.New("expected a single configuration document")
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}
