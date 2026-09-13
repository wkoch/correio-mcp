package mcpserver

import (
	"context"
	"encoding/json"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/mail"
	"github.com/wkoch/correio-mcp/internal/mirror"
	"os"
	"testing"
)

type localBackend struct {
	*fakeReader
	s *mirror.Store
}

func (b *localBackend) Inventory(_ context.Context, a config.Account, folder, cursor string, limit int) (mirror.InventoryPage, error) {
	return mirror.InventoryPage{Validity: 7, Complete: true, Messages: []mail.MessageSummary{{Reference: mail.Reference{AccountID: a.ID, Folder: folder, UIDValidity: 7, UID: 1}, Subject: "synthetic orbit"}}}, nil
}
func (b *localBackend) SyncAccount(ctx context.Context, a config.Account, q mirror.SyncRequest) (mirror.Run, error) {
	return b.s.Advance(ctx, b, a, q)
}
func (b *localBackend) SyncStatus(ctx context.Context, a, r string) (mirror.Run, error) {
	return b.s.Status(ctx, a, r)
}
func (b *localBackend) SearchLocal(ctx context.Context, q mirror.Query) (mirror.Page, error) {
	return b.s.Search(ctx, q)
}
func (b *localBackend) GetLocal(ctx context.Context, a, l string) (mirror.LocalMessage, error) {
	return b.s.Get(ctx, a, l)
}
func (b *localBackend) AnnotateLocal(ctx context.Context, a, l, n, v string) (bool, error) {
	e := b.s.Annotate(ctx, a, l, n, v)
	return e == nil, e
}
func TestMirrorMCPContracts(t *testing.T) {
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	db, e := mirror.Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	backend := &localBackend{fakeReader: &fakeReader{}, s: db}
	server, e := New(testConfig(), backend)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, e := server.Connect(ctx, st, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer ss.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "mirror-test"}, nil)
	cs, e := client.Connect(ctx, ct, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer cs.Close()
	call := func(name string, args any, bad bool) json.RawMessage {
		t.Helper()
		r, e := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if e != nil || r.IsError != bad {
			t.Fatalf("%s: %+v %v", name, r, e)
		}
		raw, _ := json.Marshal(r.StructuredContent)
		return raw
	}
	raw := call("sync_account", map[string]any{"account_id": "test", "folders": []string{"INBOX"}}, false)
	var run struct {
		Data mirror.Run `json:"data"`
	}
	if json.Unmarshal(raw, &run) != nil || run.Data.State != "complete" {
		t.Fatalf("%s", raw)
	}
	call("sync_status", map[string]any{"account_id": "test", "run_id": run.Data.ID}, false)
	call("sync_status", map[string]any{"account_id": "test"}, false)
	raw = call("search_local", map[string]any{"account_id": "test", "text": "orbit"}, false)
	var page struct {
		Data mirror.Page `json:"data"`
	}
	json.Unmarshal(raw, &page)
	if len(page.Data.Messages) != 1 {
		t.Fatalf("%s", raw)
	}
	local := page.Data.Messages[0].LocalID
	call("annotate_local", map[string]any{"account_id": "test", "local_id": local, "name": "pending", "value": "review"}, false)
	call("get_local_message", map[string]any{"account_id": "test", "local_id": local}, false)
	call("reconcile_scope", map[string]any{"account_id": "test", "folders": []string{"INBOX"}}, false)
	call("search_local", map[string]any{"account_id": "test", "limit": 201}, true)
	call("search_local", map[string]any{"account_id": "test", "sql": "DROP TABLE occurrences"}, true)
	call("sync_account", map[string]any{"account_id": "other"}, true)
}
