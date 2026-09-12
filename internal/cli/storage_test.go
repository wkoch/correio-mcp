package cli

import (
	"github.com/wkoch/correio-mcp/internal/config"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testConfig() config.Config {
	return config.Config{Limits: config.DefaultLimits(), Accounts: []config.Account{{ID: "test", Host: "imap.example.test", Port: 993, Username: "login", Email: "user@example.test", CredentialRef: "test"}}}
}

func TestPrivateConfiguration(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	state, err := openState(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	cfg, err := state.Load()
	if err != nil || len(cfg.Accounts) != 0 {
		t.Fatalf("%+v %v", cfg, err)
	}
	if _, err := openState(dir); err == nil {
		t.Fatal("concurrent writer accepted")
	}
	if err := state.Save(testConfig()); err != nil {
		t.Fatal(err)
	}
	cfg, err = state.Load()
	if err != nil || cfg.Accounts[0].Username != "login" {
		t.Fatalf("%+v %v", cfg, err)
	}
	for path, mode := range map[string]os.FileMode{dir: 0700, filepath.Join(dir, "config.json"): 0600} {
		st, err := os.Stat(path)
		if err != nil || st.Mode().Perm() != mode {
			t.Fatalf("mode %v %v", st, err)
		}
	}
	invalid := testConfig()
	invalid.Accounts[0].CredentialRef = "other"
	if err := state.Save(invalid); err == nil {
		t.Fatal("invalid config accepted")
	}
	oversized := testConfig()
	oversized.Accounts[0].Username = strings.Repeat("x", config.MaxConfigBytes)
	if err := state.Save(oversized); err == nil {
		t.Fatal("oversized config persisted")
	}
	if cfg, err := state.Load(); err != nil || cfg.Accounts[0].Username != "login" {
		t.Fatal("failed save changed config")
	}
	if err := state.Save(config.Config{Limits: config.DefaultLimits()}); err != nil {
		t.Fatal(err)
	}
	cfg, err = state.Load()
	if err != nil || len(cfg.Accounts) != 0 {
		t.Fatal("last account removal failed")
	}
}

func TestConfigurationRejectsUnsafeFiles(t *testing.T) {
	for _, mode := range []string{"symlink", "public", "directory", "secret", "oversized"} {
		t.Run(mode, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "private")
			state, err := openState(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer state.Close()
			path := filepath.Join(dir, "config.json")
			switch mode {
			case "symlink":
				target := filepath.Join(t.TempDir(), "target")
				os.WriteFile(target, []byte("{}"), 0600)
				os.Symlink(target, path)
			case "public":
				os.WriteFile(path, []byte("{}"), 0644)
			case "directory":
				os.Mkdir(path, 0700)
			case "secret":
				os.WriteFile(path, []byte(`{"password":"synthetic-secret"}`), 0600)
			case "oversized":
				os.WriteFile(path, make([]byte, config.MaxConfigBytes+1), 0600)
			}
			if _, err := state.Load(); err == nil {
				t.Fatal("unsafe config accepted")
			}
		})
	}
}
