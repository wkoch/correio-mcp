package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/credentials"
	"github.com/wkoch/correio-mcp/internal/imap"
	"github.com/wkoch/correio-mcp/internal/journal"
	"github.com/wkoch/correio-mcp/internal/mail"
	"github.com/wkoch/correio-mcp/internal/mcpserver"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSessionDoesNotOwnIdleJournal(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	s, err := openState(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Accounts: []config.Account{{ID: "test", Host: "imap.example.test", Port: 993, Username: "test", Email: "test@example.test", CredentialRef: "test"}}, Limits: config.DefaultLimits()}
	if err := s.Save(cfg); err != nil {
		t.Fatal(err)
	}
	s.Close()
	started := make(chan struct{})
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := Runner{Secrets: func() (credentials.SecretStore, error) { return &fakeStore{}, nil }, Serve: func(ctx context.Context, _ config.Config, _ mcpserver.Reader) error {
		close(started)
		<-ctx.Done()
		return nil
	}}
	go func() { done <- r.Run(ctx, []string{"--data-dir", dir, "serve"}) }()
	<-started
	check := Runner{Secrets: r.Secrets, Inspect: func(context.Context, config.Account, credentials.SecretStore) (mail.AccountStatus, error) {
		return mail.AccountStatus{Connected: true}, nil
	}}
	probe, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	if err := check.Run(probe, []string{"--data-dir", dir, "account", "check", "--id", "test"}); err != nil {
		t.Errorf("idle session blocks check: %v", err)
	}
	cancel()
	<-done
}

// These helpers run the production Runner and stdio transport in independent
// processes. Only the IMAP dependency is replaced; locking and disk are real.
type persistentFake struct {
	*imap.Inspector
	j   *journal.Store
	dir string
}

func (f *persistentFake) Inspect(_ context.Context, a config.Account) (mail.AccountStatus, error) {
	return mail.AccountStatus{AccountID: a.ID, Connected: true, TLSVersion: "TLS 1.3", Capabilities: []string{"MOVE", "UIDPLUS"}, UIDMoveAdvertised: true, UIDPlusAdvertised: true}, nil
}
func (f *persistentFake) CreateFolder(ctx context.Context, a config.Account, folder, id string) (mail.FolderResult, error) {
	intent, _ := json.Marshal(folder)
	sum := sha256.Sum256(intent)
	spec := journal.Spec{AccountID: a.ID, ID: id, Kind: "create_folder", Fingerprint: hex.EncodeToString(sum[:]), Intent: intent}
	rec, err := f.j.Execute(ctx, spec, func() journal.Outcome {
		// A second execution, even in another process, must fail the test.
		marker := filepath.Join(f.dir, id+".effect")
		file, e := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return journal.Outcome{State: "failed", ErrorCode: "duplicate_effect"}
		}
		file.Close()
		if id == "crash" {
			select {}
		}
		time.Sleep(100 * time.Millisecond)
		raw, _ := json.Marshal(mail.FolderResult{AccountID: a.ID, OperationID: id, Folder: folder, Status: "created"})
		return journal.Outcome{State: "succeeded", Result: raw}
	})
	if err != nil {
		return mail.FolderResult{}, err
	}
	if rec.State == "uncertain" {
		return mail.FolderResult{}, imap.ErrOperationUncertain
	}
	if rec.State != "succeeded" {
		return mail.FolderResult{}, errors.New("unexpected outcome")
	}
	var out mail.FolderResult
	err = json.Unmarshal(rec.Result, &out)
	return out, err
}
func TestConcurrentStdioHelper(t *testing.T) {
	dir := os.Getenv("CORREIO_SESSION_TEST_DIR")
	if dir == "" {
		return
	}
	runner := Runner{Secrets: func() (credentials.SecretStore, error) { return &fakeStore{}, nil },
		Serve: func(ctx context.Context, cfg config.Config, reader mcpserver.Reader) error {
			r := reader.(*sessionReader)
			base, _ := imap.NewInspector(&fakeStore{}, imap.Options{})
			r.backend = func(j *journal.Store) backend { return &persistentFake{Inspector: base.WithJournal(j), j: j, dir: dir} }
			return mcpserver.Run(ctx, cfg, r)
		}}
	if err := runner.Run(context.Background(), []string{"--data-dir", dir, "serve"}); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}
func TestConcurrentStdioSessions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	state, err := openState(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Accounts: []config.Account{{ID: "test", Host: "imap.example.test", Port: 993, Username: "test", Email: "test@example.test", CredentialRef: "test"}}, Limits: config.DefaultLimits()}
	if err := state.Save(cfg); err != nil {
		t.Fatal(err)
	}
	state.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	type peer struct {
		s      *mcp.ClientSession
		cmd    *exec.Cmd
		stderr *bytes.Buffer
		err    error
	}
	connect := func() peer {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestConcurrentStdioHelper$")
		cmd.Env = append(os.Environ(), "CORREIO_SESSION_TEST_DIR="+dir)
		stderr := new(bytes.Buffer)
		cmd.Stderr = stderr
		client := mcp.NewClient(&mcp.Implementation{Name: "simultaneous-test", Version: "1"}, nil)
		s, e := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
		return peer{s, cmd, stderr, e}
	}
	peers := make(chan peer, 2)
	go func() { peers <- connect() }()
	go func() { peers <- connect() }()
	a, b := <-peers, <-peers
	for _, p := range []peer{a, b} {
		if p.err != nil {
			t.Fatal(p.err)
		}
		defer p.s.Close()
		listed, e := p.s.ListTools(ctx, nil)
		if e != nil || len(listed.Tools) != 16 {
			t.Fatalf("list: %v %v", listed, e)
		}
		result, e := p.s.CallTool(ctx, &mcp.CallToolParams{Name: "account_status", Arguments: map[string]any{"account_id": "test"}})
		if e != nil || result.IsError || !strings.Contains(fmt.Sprint(result.StructuredContent), "true") {
			t.Fatalf("status: %+v %v", result, e)
		}
	}
	call := func(p peer, id string) (*mcp.CallToolResult, error) {
		return p.s.CallTool(ctx, &mcp.CallToolParams{Name: "create_folder", Arguments: map[string]any{"account_id": "test", "folder": "Synthetic", "operation_id": id}})
	}
	results := make(chan error, 2)
	for _, p := range []peer{a, b} {
		go func(p peer) {
			r, e := call(p, "shared")
			if e == nil && r.IsError {
				e = fmt.Errorf("tool: %+v", r)
			}
			results <- e
		}(p)
	}
	for range 2 {
		if e := <-results; e != nil {
			t.Fatal(e)
		}
	}
	// Distinct persistent operations must both survive the next reload.
	for i, p := range []peer{a, b} {
		go func(p peer, id string) {
			r, e := call(p, id)
			if e == nil && r.IsError {
				e = errors.New("write failed")
			}
			results <- e
		}(p, fmt.Sprintf("distinct%d", i))
	}
	for range 2 {
		if e := <-results; e != nil {
			t.Fatal(e)
		}
	}
	if e := a.s.Close(); e != nil {
		t.Fatal(e)
	}
	c := connect()
	if c.err != nil {
		t.Fatal(c.err)
	}
	defer c.s.Close()
	r, e := call(c, "shared")
	if e != nil || r.IsError {
		t.Fatalf("reconnect replay: %+v %v", r, e)
	}

	// Disconnect an active client. Its completed effect remains replayable.
	transient := connect()
	if transient.err != nil {
		t.Fatal(transient.err)
	}
	disconnected := make(chan struct{})
	go func() { defer close(disconnected); call(transient, "disconnect") }()
	waitEffect := func(id string) {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			if _, err := os.Stat(filepath.Join(dir, id+".effect")); err == nil {
				return
			}
			select {
			case <-deadline:
				t.Fatal("effect not reached")
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	waitEffect("disconnect")
	transient.s.Close()
	<-disconnected
	r, e = call(b, "disconnect")
	if e != nil || r.IsError {
		t.Fatalf("disconnect replay: %+v %v", r, e)
	}
	if transient.stderr.Len() != 0 {
		t.Fatalf("stderr: %s", transient.stderr)
	}
	// Kill the owner after durable intent and a simulated external effect.
	crashed := make(chan struct{})
	go func() { defer close(crashed); call(c, "crash") }()
	deadline := time.After(3 * time.Second)
	for {
		if _, e := os.Stat(filepath.Join(dir, "crash.effect")); e == nil {
			break
		}
		select {
		case <-deadline:
			t.Fatal("no crash checkpoint")
		case <-time.After(10 * time.Millisecond):
		}
	}
	// New clients initialize/list even while another operation holds the journal.
	d := connect()
	if d.err != nil {
		t.Fatal(d.err)
	}
	defer d.s.Close()
	if _, e := d.s.ListTools(ctx, nil); e != nil {
		t.Fatal(e)
	}

	// A canceled waiter must not execute later after the owner releases the lock.
	waitCtx, stopWait := context.WithTimeout(ctx, 60*time.Millisecond)
	_, waitErr := d.s.CallTool(waitCtx, &mcp.CallToolParams{Name: "create_folder", Arguments: map[string]any{"account_id": "test", "folder": "Synthetic", "operation_id": "canceled"}})
	stopWait()
	if waitErr == nil {
		t.Fatal("waiter ignored deadline")
	}
	if e := c.cmd.Process.Kill(); e != nil {
		t.Fatal(e)
	}
	<-crashed
	r, e = b.s.CallTool(ctx, &mcp.CallToolParams{Name: "operation_status", Arguments: map[string]any{"account_id": "test", "operation_id": "crash"}})
	if e != nil || r.IsError || !strings.Contains(fmt.Sprint(r.StructuredContent), "uncertain") {
		t.Fatalf("recovery: %+v %v", r, e)
	}
	r, e = call(d, "crash")
	if e != nil || !r.IsError || !strings.Contains(fmt.Sprint(r.StructuredContent), "operation_uncertain") {
		t.Fatalf("unsafe replay: %+v %v", r, e)
	}

	if _, err := os.Stat(filepath.Join(dir, "canceled.effect")); !os.IsNotExist(err) {
		t.Fatalf("canceled waiter executed: %v", err)
	}
	for _, id := range []string{"shared", "distinct0", "distinct1"} {
		r, e = b.s.CallTool(ctx, &mcp.CallToolParams{Name: "operation_status", Arguments: map[string]any{"account_id": "test", "operation_id": id}})
		if e != nil || r.IsError || !strings.Contains(fmt.Sprint(r.StructuredContent), "succeeded") {
			t.Fatalf("lost record: %+v %v", r, e)
		}
	}
	for _, p := range []peer{a, b, c, d} {
		p.s.Close()
		if p.stderr.Len() != 0 {
			t.Fatalf("stderr: %s", p.stderr)
		}
	}
}

func TestSessionWaitCancellationAndProfileChanges(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	state, err := openState(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Accounts: []config.Account{{ID: "test", Host: "imap.example.test", Port: 993, Username: "test", Email: "test@example.test", CredentialRef: "test"}}, Limits: config.DefaultLimits()}
	if err := state.Save(cfg); err != nil {
		t.Fatal(err)
	}
	reader := &sessionReader{dir: dir, cfg: cfg, backend: func(j *journal.Store) backend {
		base, _ := imap.NewInspector(&fakeStore{}, imap.Options{Journal: j})
		return &persistentFake{Inspector: base, j: j, dir: dir}
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	if _, err := reader.Inspect(ctx, cfg.Accounts[0]); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wait: %v", err)
	}
	// Enrollment must not touch Keychain or prompt while another operation owns state.
	runner := Runner{Secrets: func() (credentials.SecretStore, error) {
		t.Fatal("credentials accessed under contention")
		return nil, nil
	}}
	for _, args := range [][]string{{"account", "remove", "--id", "test"}, {"account", "add", "--id", "new", "--host", "imap.example.test", "--username", "new", "--email", "new@example.test"}} {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
		err := runner.Run(ctx, append([]string{"--data-dir", dir}, args...))
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("enrollment contention: %v", err)
		}
	}
	state.Close()
	if _, err := reader.Inspect(context.Background(), cfg.Accounts[0]); err != nil {
		t.Fatal(err)
	}
	// Remove while the session is idle; its cached profile must never be used.
	runner = Runner{Secrets: func() (credentials.SecretStore, error) { return &fakeStore{}, nil }}
	if err := runner.Run(context.Background(), []string{"--data-dir", dir, "account", "remove", "--id", "test"}); err != nil {
		t.Fatal(err)
	}
	server, err := mcpserver.New(cfg, reader)
	if err != nil {
		t.Fatal(err)
	}
	st, ct := mcp.NewInMemoryTransports()
	ctx, cancel = context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "profile-test", Version: "1"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	result, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "account_status", Arguments: map[string]any{"account_id": "test"}})
	if err != nil || !result.IsError || !strings.Contains(fmt.Sprint(result.StructuredContent), "configuration_changed") {
		t.Fatalf("profile: %+v %v", result, err)
	}
}
