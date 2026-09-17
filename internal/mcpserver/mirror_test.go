package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/mail"
	"github.com/wkoch/correio-mcp/internal/mirror"
	"os"
	"strconv"
	"testing"
	"time"
)

type localBackend struct {
	bodyFailure error
	*fakeReader
	s    *mirror.Store
	size int
}

func (b *localBackend) GetMessage(ctx context.Context, a config.Account, ref mail.Reference, limit int) (mail.MessageContent, error) {
	if b.bodyFailure != nil && ref.UID == 2 {
		return mail.MessageContent{}, b.bodyFailure
	}
	return mail.MessageContent{MessageSummary: mail.MessageSummary{Reference: ref}, Body: "synthetic body", BodyLimit: limit, Untrusted: true}, nil
}
func (b *localBackend) Inventory(_ context.Context, a config.Account, folder, cursor string, limit int) (mirror.InventoryPage, error) {
	if b.size > 0 {
		start, _ := strconv.Atoi(cursor)
		end := min(start+limit, b.size)
		p := mirror.InventoryPage{Validity: 7, Complete: end == b.size}
		for i := start; i < end; i++ {
			p.Messages = append(p.Messages, mail.MessageSummary{Reference: mail.Reference{AccountID: a.ID, Folder: folder, UIDValidity: 7, UID: uint32(i + 1)}, Subject: "synthetic orbit", MessageID: fmt.Sprintf("id-%d", i), References: []string{fmt.Sprintf("id-%d", i-1)}, From: []string{"sender@example.test"}, To: []string{"recipient@example.test"}})
		}
		if !p.Complete {
			p.Cursor = strconv.Itoa(end)
		}
		return p, nil
	}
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
func TestMirrorMCPContracts(t *testing.T)        { testMirrorMCP(t, 0) }
func TestMirrorMCPLargePublication(t *testing.T) { testMirrorMCP(t, 4057) }
func testMirrorMCP(t *testing.T, size int) {
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	db, e := mirror.Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	backend := &localBackend{fakeReader: &fakeReader{}, s: db, size: size}
	cfg := testConfig()
	cfg.Limits.MaxPageSize = 200
	server, e := New(cfg, backend)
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
	if json.Unmarshal(raw, &run) != nil {
		t.Fatal(string(raw))
	}
	for i := 0; run.Data.State == "paused" && i < 100; i++ {
		started := time.Now()
		raw = call("sync_account", map[string]any{"account_id": "test", "run_id": run.Data.ID, "page_size": 100, "max_pages": 1}, false)
		if time.Since(started) >= 30*time.Second {
			t.Fatal("MCP budget exceeded")
		}
		if json.Unmarshal(raw, &run) != nil || run.Data.Error != "" {
			t.Fatal(string(raw))
		}
	}
	if run.Data.State != "complete" {
		t.Fatalf("%s", raw)
	}
	if size > 0 {
		// Publish another large folder with thousands of existing occurrences and cross-folder edges.
		raw = call("sync_account", map[string]any{"account_id": "test", "folders": []string{"Archive"}, "page_size": 100, "max_pages": 1}, false)
		json.Unmarshal(raw, &run)
		for i := 0; run.Data.State == "paused" && i < 100; i++ {
			raw = call("sync_account", map[string]any{"account_id": "test", "run_id": run.Data.ID, "page_size": 100, "max_pages": 1}, false)
			json.Unmarshal(raw, &run)
			if run.Data.Error != "" {
				t.Fatal(string(raw))
			}
		}
		if run.Data.State != "complete" {
			t.Fatal(string(raw))
		}
	}
	call("sync_status", map[string]any{"account_id": "test", "run_id": run.Data.ID}, false)
	call("sync_status", map[string]any{"account_id": "test"}, false)
	raw = call("search_local", map[string]any{"account_id": "test", "text": "orbit"}, false)
	var page struct {
		Data mirror.Page `json:"data"`
	}
	json.Unmarshal(raw, &page)
	if len(page.Data.Messages) == 0 {
		t.Fatalf("%s", raw)
	}
	counts := call("aggregate_local", map[string]any{"account_id": "test", "text": "orbit", "group_by": "folder", "limit": 1}, false)
	var aggregate struct {
		Data mirror.AggregatePage `json:"data"`
	}
	if json.Unmarshal(counts, &aggregate) != nil || aggregate.Data.Total == 0 || len(aggregate.Data.Groups) != 1 {
		t.Fatalf("%s", counts)
	}
	call("aggregate_local", map[string]any{"account_id": "other"}, true)
	call("aggregate_local", map[string]any{"account_id": "test", "group_by": "invalid"}, true)
	call("aggregate_local", map[string]any{"account_id": "test", "limit": 201}, true)
	compactRaw := call("search_local", map[string]any{"account_id": "test", "text": "orbit", "compact": true}, false)
	var compact struct {
		Data mirror.Page `json:"data"`
	}
	if json.Unmarshal(compactRaw, &compact) != nil || !compact.Data.Compact || !compact.Data.Untrusted || len(compact.Data.CompactMessages) == 0 || len(compact.Data.Messages) != 0 || compact.Data.Limit != 10 {
		t.Fatalf("%s", compactRaw)
	}
	if compact.Data.CompactMessages[0].LocalID != page.Data.Messages[0].LocalID {
		t.Fatal("compact identity changed")
	}
	call("get_local_message", map[string]any{"account_id": "test", "local_id": compact.Data.CompactMessages[0].LocalID}, false)
	call("aggregate_local", map[string]any{"account_id": "test", "compact": true}, true)
	local := page.Data.Messages[0].LocalID
	call("annotate_local", map[string]any{"account_id": "test", "local_id": local, "name": "pending", "value": "review"}, false)
	call("get_local_message", map[string]any{"account_id": "test", "local_id": local}, false)
	call("reconcile_scope", map[string]any{"account_id": "test", "folders": []string{"INBOX"}}, false)
	call("search_local", map[string]any{"account_id": "test", "limit": 201}, true)
	call("search_local", map[string]any{"account_id": "test", "sql": "DROP TABLE occurrences"}, true)
	call("sync_account", map[string]any{"account_id": "other"}, true)
}

func TestMirrorMCPBodyFailuresAndRetry(t *testing.T) {
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	db, e := mirror.Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	backend := &localBackend{fakeReader: &fakeReader{}, s: db, size: 3, bodyFailure: &mail.ReadFailure{Code: "invalid_mime", Message: "private"}}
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
	cs, e := mcp.NewClient(&mcp.Implementation{Name: "body-test"}, nil).Connect(ctx, ct, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer cs.Close()
	call := func(name string, args any, out any) {
		t.Helper()
		result, e := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if e != nil || result.IsError {
			t.Fatalf("tool %s: %v %+v", name, e, result)
		}
		raw, e := json.Marshal(result.StructuredContent)
		if e != nil {
			t.Fatal(e)
		}
		if e = json.Unmarshal(raw, out); e != nil {
			t.Fatal(e)
		}
	}
	var run struct {
		Data mirror.Run `json:"data"`
	}
	q := map[string]any{"account_id": "test", "folders": []string{"INBOX"}, "body_policy": "missing", "max_bodies": 3}
	for i := 0; i < 10; i++ {
		call("sync_account", q, &run)
		q["run_id"] = run.Data.ID
		if run.Data.State == "complete" {
			break
		}
	}
	if run.Data.State != "complete" || run.Data.ImportedBodies != 2 || run.Data.FailedBodies != 1 || run.Data.PendingBodies != 0 {
		t.Fatalf("%+v", run)
	}
	call("sync_status", map[string]any{"account_id": "test", "run_id": run.Data.ID}, &run)
	if len(run.Data.BodyFailures) != 1 || run.Data.BodyFailures[0].Phase != "body_import" || run.Data.BodyFailures[0].Code != "invalid_mime" {
		t.Fatalf("%+v", run)
	}
	var page struct {
		Data mirror.Page `json:"data"`
	}
	call("search_local", map[string]any{"account_id": "test", "body_state": "failed", "limit": 1}, &page)
	if len(page.Data.Messages) != 1 || page.Data.Messages[0].Reference.UID != 2 {
		t.Fatalf("%+v", page)
	}
	backend.bodyFailure = nil
	q["retry_body_failures"] = true
	call("sync_account", q, &run)
	if run.Data.ImportedBodies != 3 || run.Data.FailedBodies != 0 || len(run.Data.BodyFailures) != 0 {
		t.Fatalf("%+v", run)
	}
}

func (b *localBackend) AggregateLocal(ctx context.Context, q mirror.AggregateQuery) (mirror.AggregatePage, error) {
	return b.s.Aggregate(ctx, q)
}
