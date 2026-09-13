package config

import (
	"strings"
	"testing"
)

func validAccount() Account {
	return Account{ID: "work", Host: "imap.example.test", Port: 993, Username: "user@example.test", Email: "user@example.test", CredentialRef: "work"}
}

func TestAccountValidation(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Account)
	}{
		{"missing id", func(a *Account) { a.ID = "" }},
		{"unsafe id", func(a *Account) { a.ID = "../work" }},
		{"missing host", func(a *Account) { a.Host = "" }},
		{"URL instead of host", func(a *Account) { a.Host = "https://imap.example.test" }},
		{"host with port", func(a *Account) { a.Host = "imap.example.test:993" }},
		{"invalid port", func(a *Account) { a.Port = 65536 }},
		{"zero port", func(a *Account) { a.Port = 0 }},
		{"missing login", func(a *Account) { a.Username = " " }},
		{"login injection", func(a *Account) { a.Username = "user\r\nLOGIN" }},
		{"invalid email", func(a *Account) { a.Email = "invalid" }},
		{"display name", func(a *Account) { a.Email = "User <user@example.test>" }},
		{"different credential", func(a *Account) { a.CredentialRef = "personal" }},
	}
	if err := validAccount().Validate(); err != nil {
		t.Fatal(err)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := validAccount()
			tt.change(&a)
			if a.Validate() == nil {
				t.Fatal("accepted invalid account")
			}
		})
	}
}

func TestDecodeProfilesAndDefaults(t *testing.T) {
	cfg, err := Decode(strings.NewReader(`{"accounts":[{"id":"work","host":"imap.example.test","port":993,"username":"explicit-login@example.test","email":"mail@example.test","credential_ref":"work"},{"id":"personal","host":"imap.example.test","port":993,"username":"other","email":"other@example.test","credential_ref":"personal"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Accounts) != 2 || cfg.Accounts[0].Username != "explicit-login@example.test" {
		t.Fatalf("profiles changed: %+v", cfg)
	}
	if cfg.Limits.PageSize != 50 || cfg.Limits.MaxPageSize != 200 || cfg.Limits.BodyBytes != 65536 || cfg.Limits.MaxMoveMessages != 200 {
		t.Fatalf("wrong defaults: %+v", cfg.Limits)
	}
}

func TestDecodeRejectsUnsafeConfiguration(t *testing.T) {
	for _, input := range []string{
		`{"accounts":[]}`,
		`{"password":"never-accepted"}`,
		`{"insecure_skip_verify":true}`,
		`{} {}`,
		`{"limits":{"page_size":-1}}`,
	} {
		if _, err := Decode(strings.NewReader(input)); err == nil {
			t.Fatalf("accepted %s", input)
		}
	}
	a := validAccount()
	if err := (Config{Accounts: []Account{a, a}, Limits: DefaultLimits()}).Validate(); err == nil {
		t.Fatal("accepted duplicate account ids")
	}
}

func TestLimits(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Limits)
	}{
		{"page above max", func(l *Limits) { l.PageSize = 201 }},
		{"max above ceiling", func(l *Limits) { l.MaxPageSize = 201 }},
		{"negative body", func(l *Limits) { l.BodyBytes = -1 }},
		{"body above ceiling", func(l *Limits) { l.BodyBytes = 65537 }},
		{"oversized plan", func(l *Limits) { l.MaxMoveMessages = 201 }},
		{"zero page", func(l *Limits) { l.PageSize = 0 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := DefaultLimits()
			tt.change(&l)
			if l.Validate() == nil {
				t.Fatal("accepted invalid limits")
			}
		})
	}
	l := Limits{PageSize: 10, MaxPageSize: 20, BodyBytes: 1024, MaxMoveMessages: 5}
	if err := l.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestDecodeBoundsAndRedactsErrors(t *testing.T) {
	for _, input := range []string{
		strings.Repeat(" ", MaxConfigBytes+1),
		`{"accidentally-pasted-secret":"private-value"}`,
		`{"accounts":invalid-secret}`,
	} {
		_, err := Decode(strings.NewReader(input))
		if err == nil {
			t.Fatal("accepted oversized or invalid config")
		}
		if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "private-value") {
			t.Fatalf("error exposed input: %v", err)
		}
	}
}

func TestDecodePartialLimits(t *testing.T) {
	input := `{"accounts":[{"id":"work","host":"imap.example.test","port":993,"username":"user","email":"user@example.test","credential_ref":"work"}],"limits":{"page_size":10}}`
	cfg, err := Decode(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Limits.PageSize != 10 || cfg.Limits.BodyBytes != 65536 {
		t.Fatalf("defaults lost: %+v", cfg.Limits)
	}
	if _, err := Decode(strings.NewReader(strings.Replace(input, `"page_size":10`, `"page_size":0`, 1))); err == nil {
		t.Fatal("explicit zero accepted")
	}
}

func TestDraftSettingsValidation(t *testing.T) {
	a := validAccount()
	a.Aliases = []string{"alias@example.test"}
	a.DraftsFolder = "INBOX/Rascunhos"
	if e := a.Validate(); e != nil {
		t.Fatal(e)
	}
	a.Aliases = []string{"alias@example.test\r\nBcc: x@example.test"}
	if a.Validate() == nil {
		t.Fatal("alias injection accepted")
	}
	a.Aliases = nil
	a.DraftsFolder = "INBOX\r\nCREATE evil"
	if a.Validate() == nil {
		t.Fatal("folder injection accepted")
	}
}
