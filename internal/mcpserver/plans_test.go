package mcpserver

import (
	"context"
	"encoding/json"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/credentials"
	"github.com/wkoch/correio-mcp/internal/imap"
	"github.com/wkoch/correio-mcp/internal/journal"
	"github.com/wkoch/correio-mcp/internal/mail"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

type planBackend struct {
	fakeWriter
	inspector *imap.Inspector
}

func (p *planBackend) PlanMoves(ctx context.Context, a config.Account, items []mail.MoveItem) (mail.MovePlan, error) {
	return p.inspector.PlanMoves(ctx, a, items)
}
func (p *planBackend) OperationStatus(ctx context.Context, a config.Account, id string) (mail.OperationStatus, error) {
	return p.inspector.OperationStatus(ctx, a, id)
}
func (p *planBackend) ApplyMoves(ctx context.Context, a config.Account, id string) (mail.MovesResult, error) {
	return p.inspector.ApplyMoves(ctx, a, id)
}
func (p *planBackend) ReconcileMoves(ctx context.Context, a config.Account, id string) (mail.MoveReconciliation, error) {
	return p.inspector.ReconcileMoves(ctx, a, id)
}

type noSecrets struct{}

func (noSecrets) Get(string) ([]byte, error) { return nil, credentials.ErrNotFound }
func (noSecrets) Set(string, []byte) error   { return credentials.ErrUnavailable }
func (noSecrets) Delete(string) error        { return credentials.ErrUnavailable }
func TestPlanHelper(t *testing.T) {
	if os.Getenv("CORREIO_MCP_PLAN_HELPER") != "1" {
		return
	}
	store, err := journal.Open(os.Getenv("CORREIO_MCP_PLAN_DIR"))
	if err != nil {
		os.Exit(2)
	}
	inspector, err := imap.NewInspector(noSecrets{}, imap.Options{Journal: store})
	if err != nil {
		os.Exit(2)
	}
	err = Run(context.Background(), testConfig(), &planBackend{inspector: inspector})
	store.Close()
	if err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}
func TestPlansSurviveStdioRestart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	connect := func() *mcp.ClientSession {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPlanHelper$")
		cmd.Env = append(os.Environ(), "CORREIO_MCP_PLAN_HELPER=1", "CORREIO_MCP_PLAN_DIR="+dir)
		client := mcp.NewClient(&mcp.Implementation{Name: "plan-test"}, nil)
		s, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := connect()
	defer s.Close()
	listed, err := s.ListTools(ctx, nil)
	if err != nil || len(listed.Tools) != 11 {
		t.Fatalf("%+v %v", listed, err)
	}
	for _, tool := range listed.Tools {
		if tool.Name == "reconcile_moves" && (tool.Annotations == nil || !tool.Annotations.ReadOnlyHint) {
			t.Fatal("reconciliation is not read-only")
		}
	}
	args := map[string]any{"account_id": "test", "items": []any{map[string]any{"reference": map[string]any{"account_id": "test", "folder": "INBOX", "uid_validity": 7, "uid": 2}, "destination": "Archive"}}}
	result, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "plan_moves", Arguments: args})
	if err != nil || result.IsError {
		t.Fatalf("%+v %v", result, err)
	}
	raw, _ := json.Marshal(result.StructuredContent)
	var plan output[mail.MovePlan]
	if json.Unmarshal(raw, &plan) != nil || plan.Data == nil {
		t.Fatal(string(raw))
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = connect()
	defer s.Close()
	result, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "operation_status", Arguments: map[string]any{"account_id": "test", "plan_id": plan.Data.PlanID}})
	if err != nil || result.IsError {
		t.Fatalf("%+v %v", result, err)
	}
	raw, _ = json.Marshal(result.StructuredContent)
	var status output[mail.OperationStatus]
	json.Unmarshal(raw, &status)
	if status.Data == nil || status.Data.State != "planned" || status.Data.Plan.Items[0].Destination != "Archive" {
		t.Fatal(string(raw))
	}
	for _, args := range []map[string]any{
		{"account_id": "test", "plan_id": ""},
		{"account_id": "other", "plan_id": plan.Data.PlanID},
		{"account_id": "test", "plan_id": plan.Data.PlanID, "destination": "Injected"},
	} {
		result, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "apply_moves", Arguments: args})
		if err != nil || !result.IsError {
			t.Fatalf("invalid apply: %+v %v", result, err)
		}
	}
	// No credentials in this subprocess: application must persist a safe,
	// unattempted outcome and expose it through operation_status after restart.
	result, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "apply_moves", Arguments: map[string]any{"account_id": "test", "plan_id": plan.Data.PlanID}})
	if err != nil || result.IsError {
		t.Fatalf("apply: %+v %v", result, err)
	}
	raw, _ = json.Marshal(result.StructuredContent)
	var applied output[mail.MovesResult]
	if json.Unmarshal(raw, &applied) != nil || applied.Data == nil || len(applied.Data.Items) != 1 || applied.Data.Items[0].Status != "not_attempted" {
		t.Fatal(string(raw))
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = connect()
	defer s.Close()
	result, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "operation_status", Arguments: map[string]any{"account_id": "test", "plan_id": plan.Data.PlanID}})
	if err != nil || result.IsError {
		t.Fatalf("status: %+v %v", result, err)
	}
	raw, _ = json.Marshal(result.StructuredContent)
	status = output[mail.OperationStatus]{}
	if json.Unmarshal(raw, &status) != nil || status.Data == nil || status.Data.State != "failed" {
		t.Fatal(string(raw))
	}
	result, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "reconcile_moves", Arguments: map[string]any{"account_id": "test", "plan_id": plan.Data.PlanID}})
	if err != nil || !result.IsError {
		t.Fatalf("reconcile: %+v %v", result, err)
	}
	raw, _ = json.Marshal(result.StructuredContent)
	var reconciled output[mail.MoveReconciliation]
	if json.Unmarshal(raw, &reconciled) != nil || reconciled.Error == nil || reconciled.Error.Code != "credentials_unavailable" {
		t.Fatal(string(raw))
	}
	for _, args := range []map[string]any{
		{"account_id": "test", "operation_id": ""},
		{"account_id": "other", "operation_id": plan.Data.PlanID},
		{"account_id": "test", "operation_id": plan.Data.PlanID, "destination": "Injected"},
	} {
		result, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "undo_moves", Arguments: args})
		if err != nil || !result.IsError {
			t.Fatalf("invalid undo: %+v %v", result, err)
		}
	}
	result, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "undo_moves", Arguments: map[string]any{"account_id": "test", "operation_id": plan.Data.PlanID}})
	if err != nil || result.IsError {
		t.Fatalf("undo: %+v %v", result, err)
	}
	raw, _ = json.Marshal(result.StructuredContent)
	var undone output[mail.MovesResult]
	if json.Unmarshal(raw, &undone) != nil || undone.Data == nil || len(undone.Data.Items) != 1 || undone.Data.Items[0].Code != "move_not_confirmed" {
		t.Fatal(string(raw))
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = connect()
	defer s.Close()
	result, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "undo_moves", Arguments: map[string]any{"account_id": "test", "operation_id": plan.Data.PlanID}})
	if err != nil || result.IsError {
		t.Fatalf("undo replay: %+v %v", result, err)
	}
	again, _ := json.Marshal(result.StructuredContent)
	if string(again) != string(raw) {
		t.Fatalf("undo replay changed: %s", again)
	}
	result, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "operation_status", Arguments: map[string]any{"account_id": "test", "operation_id": undone.Data.OperationID}})
	if err != nil || result.IsError {
		t.Fatalf("undo status: %+v %v", result, err)
	}

}

func (p *planBackend) UndoMoves(ctx context.Context, a config.Account, id string) (mail.MovesResult, error) {
	return p.inspector.UndoMoves(ctx, a, id)
}
