package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/credentials"
	"github.com/wkoch/correio-mcp/internal/journal"
	"github.com/wkoch/correio-mcp/internal/mail"
)

type fakeStore struct {
	secret       []byte
	set, removed int
	fail         error
}

func (f *fakeStore) Get(string) ([]byte, error) { return append([]byte(nil), f.secret...), nil }
func (f *fakeStore) Set(_ string, b []byte) error {
	f.set++
	if f.fail != nil {
		return f.fail
	}
	f.secret = append([]byte(nil), b...)
	return nil
}
func (f *fakeStore) Delete(string) error {
	f.removed++
	if f.fail != nil {
		return f.fail
	}
	clear(f.secret)
	return nil
}

func TestAccountLifecycleAndServe(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	var stdout, stderr bytes.Buffer
	secret := []byte("synthetic-secret")
	store := &fakeStore{}
	read := 0
	served := false
	checked := false
	runner := Runner{Out: &stdout, Err: &stderr, Secrets: func() (credentials.SecretStore, error) { return store, nil }, ReadSecret: func(context.Context) ([]byte, error) { read++; return secret, nil },
		Serve: func(_ context.Context, cfg config.Config, s credentials.SecretStore, j *journal.Store) error {
			served = true
			if len(cfg.Accounts) != 1 || s != store || j == nil {
				t.Fatal("bad serve composition")
			}
			return nil
		},
		Inspect: func(_ context.Context, a config.Account, s credentials.SecretStore) (mail.AccountStatus, error) {
			checked = true
			if a.Username != "explicit-login" || s != store {
				t.Fatal("bad check composition")
			}
			return mail.AccountStatus{}, nil
		}}
	run := func(args ...string) error {
		return runner.Run(context.Background(), append([]string{"--data-dir", dir}, args...))
	}
	add := []string{"account", "add", "--id", "test", "--host", "imap.example.test", "--username", "explicit-login", "--email", "user@example.test"}
	if err := run(add...); err != nil {
		t.Fatal(err)
	}
	if store.set != 1 || read != 1 || string(store.secret) != "synthetic-secret" || !bytes.Equal(secret, make([]byte, len(secret))) {
		t.Fatal("enrollment or buffer clearing failed")
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "config.json"))
	if bytes.Contains(raw, []byte("synthetic-secret")) || strings.Contains(stdout.String()+stderr.String(), "synthetic-secret") {
		t.Fatal("secret leaked")
	}
	if err := run("account", "check", "--id", "test"); err != nil || !checked {
		t.Fatal(err)
	}
	stdout.Reset()
	if err := run("serve"); err != nil || !served || stdout.Len() != 0 {
		t.Fatal("serve polluted stdout")
	}
	if err := run("account", "remove", "--id", "test"); err != nil || store.removed != 1 {
		t.Fatal(err)
	}
	if err := run("serve"); err == nil {
		t.Fatal("serve accepted no accounts")
	}
	if _, err := os.Stat(filepath.Join(dir, "journal")); err != nil {
		t.Fatal("removed journal")
	}
}

func TestCLIRejectsBeforeCredentials(t *testing.T) {
	for _, args := range [][]string{{"serve", "--password", "synthetic-secret"}, {"account", "add", "--id", "test"}, {"account", "check", "--id", "../bad"}, {"version", "extra"}, {"account", "remove", "--id", "unknown"}} {
		t.Run(strings.Join(args[:2], "-"), func(t *testing.T) {
			r := Runner{Secrets: func() (credentials.SecretStore, error) { t.Fatal("credentials accessed"); return nil, nil }, ReadSecret: func(context.Context) ([]byte, error) { t.Fatal("password prompted"); return nil, nil }}
			err := r.Run(context.Background(), append([]string{"--data-dir", filepath.Join(t.TempDir(), "private")}, args...))
			if err == nil || strings.Contains(err.Error(), "synthetic-secret") {
				t.Fatal(err)
			}
		})
	}
}

func TestEnrollmentFailureAndProfileConflict(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	secret := []byte("synthetic-secret")
	store := &fakeStore{fail: errors.New("synthetic-secret")}
	r := Runner{Secrets: func() (credentials.SecretStore, error) { return store, nil }, ReadSecret: func(context.Context) ([]byte, error) { return secret, nil }}
	args := []string{"--data-dir", dir, "account", "add", "--id", "test", "--host", "imap.example.test", "--username", "login", "--email", "user@example.test"}
	err := r.Run(context.Background(), args)
	if err == nil || strings.Contains(err.Error(), "synthetic-secret") {
		t.Fatal(err)
	}
	if !bytes.Equal(secret, make([]byte, len(secret))) {
		t.Fatal("secret retained")
	}
	state, err := openState(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := state.Load()
	state.Close()
	if err != nil || len(cfg.Accounts) != 1 {
		t.Fatal("profile must remain for retry")
	}
	store.fail = nil
	secret = []byte("replacement")
	if err := r.Run(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	args[9] = "different-login"
	if err := r.Run(context.Background(), args); err == nil || store.set != 2 {
		t.Fatal("profile replacement accepted")
	}
}
