package journal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func spec() Spec {
	return Spec{AccountID: "test", ID: "op1", Kind: "set_flags", Fingerprint: strings.Repeat("a", 64), Intent: json.RawMessage(`{"uid":2}`)}
}
func TestDurableReplayConflictAndPrivacy(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	run := func() Outcome {
		calls.Add(1)
		return Outcome{State: "succeeded", Result: json.RawMessage(`{"ok":true}`)}
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := s.Execute(context.Background(), spec(), run)
			if err != nil || r.State != "succeeded" {
				t.Errorf("%+v %v", r, err)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	if _, err := Open(dir); !errors.Is(err, ErrLocked) {
		t.Fatal("second process allowed", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r, err := s.Execute(context.Background(), spec(), run)
	if err != nil || r.State != "succeeded" || calls.Load() != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	changed := spec()
	changed.Fingerprint = strings.Repeat("b", 64)
	if _, err := s.Execute(context.Background(), changed, run); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		info, _ := f.Info()
		if info.Mode().Perm() != 0600 {
			t.Fatalf("file mode %o", info.Mode().Perm())
		}
	}
	info, _ := os.Stat(dir)
	if info.Mode().Perm() != 0700 {
		t.Fatal(info.Mode())
	}
}
func TestInterruptedExecutionIsNeverRepeated(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	original := s.persist
	writes := 0
	s.persist = func(r Record) error {
		writes++
		if writes == 2 {
			return errors.New("synthetic disk failure")
		}
		return original(r)
	}
	if _, err := s.Execute(context.Background(), spec(), func() Outcome { return Outcome{State: "succeeded", Result: json.RawMessage(`{"ok":true}`)} }); !errors.Is(err, ErrStorage) {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r, err := s.Execute(context.Background(), spec(), func() Outcome { t.Error("uncertain action repeated"); return Outcome{State: "succeeded"} })
	if err != nil || r.State != "uncertain" {
		t.Fatalf("%+v %v", r, err)
	}
}
func TestPlanImmutabilityExpiryAndStatus(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "journal"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := spec()
	p.Kind = "move_plan"
	p.ExpiresAt = time.Now().Add(time.Hour)
	r, err := s.Plan(p)
	if err != nil || r.State != "planned" {
		t.Fatalf("%+v %v", r, err)
	}
	r.Intent[0] = '!'
	stored, err := s.Get("test", "op1")
	if err != nil || !json.Valid(stored.Intent) {
		t.Fatal("mutable journal", err)
	}
	p.Intent = json.RawMessage(`{"uid":3}`)
	if _, err := s.Plan(p); !errors.Is(err, ErrConflict) {
		t.Fatal("changed plan", err)
	}
	if _, err := s.Get("other", "op1"); !errors.Is(err, ErrNotFound) {
		t.Fatal("account isolation", err)
	}
	p = spec()
	p.ID = "expired"
	p.Kind = "move_plan"
	p.ExpiresAt = time.Now().Add(-time.Minute)
	if _, err := s.Plan(p); !errors.Is(err, ErrExpired) {
		t.Fatal(err)
	}
}
func TestUnsafeFilesFailClosed(t *testing.T) {
	for _, mode := range []string{"directory-permission", "symlink", "corrupt"} {
		t.Run(mode, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "journal")
			if mode == "directory-permission" {
				os.Mkdir(dir, 0755)
			} else if mode == "symlink" {
				os.Symlink(t.TempDir(), dir)
			} else {
				os.Mkdir(dir, 0700)
				os.WriteFile(filepath.Join(dir, strings.Repeat("a", 64)+".json"), []byte("private corrupt data"), 0600)
			}
			if s, err := Open(dir); err == nil {
				s.Close()
				t.Fatal("unsafe journal accepted")
			} else if strings.Contains(err.Error(), "private") {
				t.Fatal("raw error leaked")
			}
		})
	}
}

func TestCrashHelper(t *testing.T) {
	if os.Getenv("CORREIO_JOURNAL_CRASH") != "1" {
		return
	}
	s, err := Open(os.Getenv("CORREIO_JOURNAL_DIR"))
	if err != nil {
		os.Exit(2)
	}
	_, _ = s.Execute(context.Background(), spec(), func() Outcome { os.Exit(19); return Outcome{} })
	os.Exit(3)
}
func TestProcessCrashRecovery(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashHelper$")
	cmd.Env = append(os.Environ(), "CORREIO_JOURNAL_CRASH=1", "CORREIO_JOURNAL_DIR="+dir)
	if err := cmd.Run(); err == nil || cmd.ProcessState.ExitCode() != 19 {
		t.Fatalf("crash helper: %v", err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r, err := s.Execute(context.Background(), spec(), func() Outcome { t.Error("repeated after process crash"); return Outcome{} })
	if err != nil || r.State != "uncertain" || r.ErrorCode != "interrupted" {
		t.Fatalf("%+v %v", r, err)
	}
}
func TestApplyExpiryAndOnce(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "journal"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now().UTC()
	s.now = func() time.Time { return now }
	p := spec()
	p.Kind = "move_plan"
	p.ExpiresAt = now.Add(time.Minute)
	if _, err := s.Plan(p); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	if _, err := s.Apply(context.Background(), p.AccountID, p.ID, func(Record) Outcome { t.Error("expired plan applied"); return Outcome{} }); !errors.Is(err, ErrExpired) {
		t.Fatal(err)
	}
	p.ID = "live"
	p.ExpiresAt = now.Add(time.Minute)
	if _, err := s.Plan(p); err != nil {
		t.Fatal(err)
	}
	calls := 0
	for i := 0; i < 2; i++ {
		r, err := s.Apply(context.Background(), p.AccountID, p.ID, func(Record) Outcome { calls++; return Outcome{State: "succeeded"} })
		if err != nil || r.State != "succeeded" {
			t.Fatalf("%+v %v", r, err)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestCheckpointPreservesPartialState(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	original := s.persist
	writes := 0
	s.persist = func(r Record) error {
		writes++
		if writes == 3 {
			return ErrStorage
		}
		return original(r)
	}
	partial := json.RawMessage(`{"items":[{"status":"succeeded"},{"status":"uncertain"},{"status":"not_attempted"}]}`)
	_, err = s.Execute(context.Background(), spec(), func() Outcome {
		if err := s.Checkpoint("test", "op1", partial); err != nil {
			t.Fatal(err)
		}
		return Outcome{State: "succeeded", Result: json.RawMessage(`{"done":true}`)}
	})
	if !errors.Is(err, ErrStorage) {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r, err := s.Get("test", "op1")
	if err != nil || r.State != "uncertain" || !bytes.Equal(r.Result, partial) {
		t.Fatalf("%+v %v", r, err)
	}
}
