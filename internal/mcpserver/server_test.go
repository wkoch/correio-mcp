package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/imap"
	"github.com/wkoch/correio-mcp/internal/mail"
)

func testConfig() config.Config {
	return config.Config{Accounts: []config.Account{{ID: "test", Host: "imap.example.org", Port: 993, Username: "test", Email: "test@example.org", CredentialRef: "test"}}, Limits: config.Limits{PageSize: 2, MaxPageSize: 3, BodyBytes: 16, MaxMoveMessages: 200}}
}

type fakeReader struct{ started, canceled chan struct{} }

func (f *fakeReader) Inspect(ctx context.Context, a config.Account) (mail.AccountStatus, error) {
	if f.started != nil {
		close(f.started)
		<-ctx.Done()
		close(f.canceled)
		return mail.AccountStatus{}, ctx.Err()
	}
	return mail.AccountStatus{AccountID: a.ID, Connected: true, Capabilities: []string{"IMAP4rev1"}}, nil
}
func (f *fakeReader) ListFolders(_ context.Context, a config.Account, cursor string, limit int) (mail.FolderPage, error) {
	return mail.FolderPage{Folders: []mail.Folder{{Name: "Projetos/Ç", Attributes: []string{}, Selectable: true}}, Limit: limit}, nil
}
func (f *fakeReader) SearchMessages(_ context.Context, a config.Account, q imap.SearchQuery) (mail.SearchPage, error) {
	if q.Subject == "fail" {
		return mail.SearchPage{}, errors.New("synthetic-password private server response")
	}
	return mail.SearchPage{Messages: []mail.MessageSummary{}, Limit: q.Limit, DateBasis: "INTERNALDATE"}, nil
}
func (f *fakeReader) GetMessage(_ context.Context, a config.Account, ref mail.Reference, limit int) (mail.MessageContent, error) {
	return mail.MessageContent{MessageSummary: mail.MessageSummary{Reference: ref, From: []string{}, To: []string{}, Flags: []string{}}, Body: "Olá", BodyLimit: limit, Untrusted: true, Attachments: []mail.Attachment{}}, nil
}

func TestStdioHelper(t *testing.T) {
	if os.Getenv("CORREIO_MCP_TEST_HELPER") != "1" {
		return
	}
	if err := Run(context.Background(), testConfig(), &fakeReader{}); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}
func TestStdioReadTools(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestStdioHelper$")
	cmd.Env = append(os.Environ(), "CORREIO_MCP_TEST_HELPER=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	init := session.InitializeResult()
	if init == nil || init.ServerInfo.Name != "correio-mcp" || init.ProtocolVersion == "" || init.Capabilities.Tools == nil {
		t.Fatalf("initialization: %+v", init)
	}
	listed, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Tools) != 4 {
		t.Fatalf("tools: %v", listed.Tools)
	}
	for _, tool := range listed.Tools {
		if tool.Name == "list_folders" {
			raw, _ := json.Marshal(tool.InputSchema)
			if !strings.Contains(string(raw), `"maximum":3`) {
				t.Fatalf("configured limit missing from schema: %s", raw)
			}
		}
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint || tool.InputSchema == nil || tool.OutputSchema == nil {
			t.Fatalf("incomplete contract: %+v", tool)
		}
	}
	for _, tc := range []struct {
		name string
		args map[string]any
		code string
	}{
		{"account_status", map[string]any{"account_id": "test"}, ""},
		{"list_folders", map[string]any{"account_id": "test"}, ""},
		{"search_messages", map[string]any{"account_id": "test", "folder": "INBOX"}, ""},
		{"get_message", map[string]any{"account_id": "test", "reference": map[string]any{"account_id": "test", "folder": "INBOX", "uid_validity": 7, "uid": 2}}, ""},
		{"account_status", map[string]any{"account_id": "missing"}, "account_not_found"},
		{"account_status", map[string]any{}, "invalid_input"},
		{"account_status", map[string]any{"account_id": nil}, "invalid_input"},
		{"search_messages", map[string]any{"account_id": "test", "folder": "INBOX", "since": "2026-02-30"}, "invalid_input"},
		{"search_messages", map[string]any{"account_id": "test", "folder": "INBOX", "flags": []string{"unknown"}}, "invalid_input"},
		{"search_messages", map[string]any{"account_id": "test", "folder": "INBOX", "subject": strings.Repeat("x", 17000)}, "invalid_input"},
		{"get_message", map[string]any{"account_id": "test", "reference": map[string]any{"account_id": "test", "folder": "INBOX", "uid_validity": 0, "uid": 2}}, "invalid_input"},

		{"account_status", map[string]any{"account_id": "test", "password": "synthetic-password"}, "invalid_input"},
		{"list_folders", map[string]any{"account_id": "test", "limit": 4}, "invalid_input"},
		{"list_folders", map[string]any{"account_id": "test", "limit": -1}, "invalid_input"},
		{"list_folders", map[string]any{"account_id": "test", "limit": "private"}, "invalid_input"},
		{"search_messages", map[string]any{"account_id": "test", "folder": "INBOX", "subject": "fail"}, "read_failed"},
		{"get_message", map[string]any{"account_id": "test", "reference": map[string]any{"account_id": "other", "folder": "INBOX", "uid_validity": 7, "uid": 2}}, "invalid_input"},
	} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tc.name, Arguments: tc.args})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		raw, _ := json.Marshal(result.StructuredContent)
		if result.IsError != (tc.code != "") || len(raw) == 0 || (tc.code != "" && !strings.Contains(string(raw), tc.code)) {
			t.Fatalf("%s: %s error=%v", tc.name, raw, result.IsError)
		}
		if strings.Contains(string(raw), "synthetic-password") || strings.Contains(string(raw), "private") {
			t.Fatal("raw error leaked")
		}
		if tc.code == "" && tc.name == "list_folders" && !strings.Contains(string(raw), `"limit":2`) {
			t.Fatal("configured default ignored")
		}
		if tc.code == "" && tc.name == "get_message" && !strings.Contains(string(raw), `"body_limit":16`) {
			t.Fatal("configured body limit ignored")
		}
	}
	if _, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "unknown", Arguments: map[string]any{}}); err == nil {
		t.Fatal("unknown tool accepted")
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr: %s", stderr.String())
	}
}

func TestCancellationReachesReader(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	backend := &fakeReader{started: make(chan struct{}), canceled: make(chan struct{})}
	server, err := New(testConfig(), backend)
	if err != nil {
		t.Fatal(err)
	}
	st, ct := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	callCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		_, err := cs.CallTool(callCtx, &mcp.CallToolParams{Name: "account_status", Arguments: map[string]any{"account_id": "test"}})
		done <- err
	}()
	select {
	case <-backend.started:
	case <-ctx.Done():
		t.Fatal("reader not started")
	}
	stop()
	select {
	case <-backend.canceled:
	case <-ctx.Done():
		t.Fatal("reader not canceled")
	}
	if err := <-done; err == nil {
		t.Fatal("call not canceled")
	}
}

func TestInvalidConstruction(t *testing.T) {
	if _, err := New(config.Config{}, &fakeReader{}); err == nil {
		t.Fatal("invalid config accepted")
	}
	if _, err := New(testConfig(), nil); err == nil {
		t.Fatal("nil reader accepted")
	}
}
