package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/mail"
)

type fakeWriter struct{ fakeReader }

func (f *fakeWriter) CreateFolder(ctx context.Context, a config.Account, folder, op string) (mail.FolderResult, error) {
	return mail.FolderResult{AccountID: a.ID, Folder: folder, OperationID: op, Status: "created"}, nil
}
func (f *fakeWriter) SetFlags(ctx context.Context, a config.Account, q mail.FlagChange) (mail.FlagsResult, error) {
	return mail.FlagsResult{OperationID: q.OperationID, Items: []mail.FlagResult{{Reference: q.References[0], Status: "succeeded", Flags: q.Add}}}, nil
}
func TestWriteStdioHelper(t *testing.T) {
	if os.Getenv("CORREIO_MCP_WRITE_HELPER") != "1" {
		return
	}
	if err := Run(context.Background(), testConfig(), &fakeWriter{}); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}
func TestWriteToolsOverStdio(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWriteStdioHelper$")
	cmd.Env = append(os.Environ(), "CORREIO_MCP_WRITE_HELPER=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "write-test"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 6 {
		t.Fatalf("got %d tools", len(tools.Tools))
	}
	for _, tool := range tools.Tools {
		if tool.Name == "create_folder" || tool.Name == "set_flags" {
			if tool.Annotations == nil || tool.Annotations.ReadOnlyHint {
				t.Fatal("write advertised read-only")
			}
		}
	}
	ref := map[string]any{"account_id": "test", "folder": "INBOX", "uid_validity": 7, "uid": 2}
	for _, tc := range []struct {
		name string
		args map[string]any
		bad  bool
	}{
		{"create_folder", map[string]any{"account_id": "test", "folder": "Projetos/Ç", "operation_id": "create1"}, false},
		{"create_folder", map[string]any{"account_id": "test", "folder": "Projetos/Ç"}, true},
		{"set_flags", map[string]any{"account_id": "test", "operation_id": "flags1", "references": []any{ref}, "add": []string{"\\Seen"}}, false},
		{"set_flags", map[string]any{"account_id": "test", "operation_id": "flags2", "references": []any{ref}, "add": []string{"\\Deleted"}}, true},
		{"set_flags", map[string]any{"account_id": "test", "operation_id": "flags3", "references": []any{ref}, "add": []string{"\\Seen"}, "remove": []string{"\\Seen"}}, true},
		{"set_flags", map[string]any{"account_id": "test", "operation_id": "flags4", "references": []any{}}, true},
	} {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tc.name, Arguments: tc.args})
		if err != nil || res.IsError != tc.bad {
			t.Fatalf("%s: %+v %v", tc.name, res, err)
		}
		if !tc.bad {
			raw, _ := json.Marshal(res.StructuredContent)
			if !bytes.Contains(raw, []byte("operation_id")) {
				t.Fatal("operation identity lost")
			}
		}
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	if stderr.Len() != 0 {
		t.Fatal(stderr.String())
	}
}
