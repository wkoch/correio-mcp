package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/mail"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

type fakeDrafter struct{ fakeReader }

func (*fakeDrafter) DraftSettings(context.Context, config.Account, string) (mail.DraftSettings, error) {
	return mail.DraftSettings{Identities: []string{"test@example.org"}, Candidates: []string{"Drafts"}, Folder: "Drafts", UIDValidity: 7, Blockers: []string{}}, nil
}
func (*fakeDrafter) PlanDraft(_ context.Context, a config.Account, q mail.DraftRequest) (mail.DraftPlan, error) {
	if q.Mode != "reply_all" || q.To == nil || len(*q.To) != 1 || q.Cc == nil || len(*q.Cc) != 0 || q.Body != "Olá" {
		return mail.DraftPlan{}, errInput
	}
	return mail.DraftPlan{PlanID: "plan", AccountID: a.ID, Original: q.Original, Body: q.Body, Sender: q.Sender, To: *q.To, Cc: *q.Cc, ExpiresAt: time.Now(), ContentHash: strings.Repeat("a", 64), Warnings: []string{}, Blockers: []string{}}, nil
}
func (*fakeDrafter) ApplyDraft(_ context.Context, _ config.Account, id, hash string) (mail.DraftResult, error) {
	if hash != strings.Repeat("a", 64) {
		return mail.DraftResult{}, errInput
	}
	return mail.DraftResult{PlanID: id, State: "succeeded", Stage: "verified"}, nil
}
func (*fakeDrafter) GetDraft(_ context.Context, _ config.Account, r mail.Reference) (mail.DraftSnapshot, error) {
	return mail.DraftSnapshot{Reference: r, Body: "Olá", Untrusted: true, IsDraft: true}, nil
}
func (*fakeDrafter) ReconcileDraft(_ context.Context, _ config.Account, id string) (mail.DraftResult, error) {
	return mail.DraftResult{PlanID: id, State: "uncertain", Stage: "reconciliation"}, nil
}
func TestDraftStdioHelper(t *testing.T) {
	if os.Getenv("CORREIO_DRAFT_STDIO") != "1" {
		return
	}
	if Run(context.Background(), testConfig(), &fakeDrafter{}) != nil {
		os.Exit(2)
	}
	os.Exit(0)
}
func TestDraftToolsStdio(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDraftStdioHelper$")
	cmd.Env = append(os.Environ(), "CORREIO_DRAFT_STDIO=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "draft-test"}, nil)
	s, e := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	listed, e := s.ListTools(ctx, nil)
	if e != nil || len(listed.Tools) != 9 {
		t.Fatal(listed, e)
	}
	for _, tool := range listed.Tools {
		if tool.Name == "apply_draft" || tool.Name == "plan_draft" {
			if tool.Annotations.ReadOnlyHint || !strings.Contains(tool.Description, "no tool sends mail") {
				t.Fatal("missing safety contract")
			}
		}
	}
	ref := map[string]any{"account_id": "test", "folder": "INBOX", "uid_validity": 7, "uid": 2}
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"draft_settings", map[string]any{"account_id": "test"}},
		{"plan_draft", map[string]any{"account_id": "test", "request": map[string]any{"original": ref, "mode": "reply_all", "sender": "test@example.org", "body": "Olá", "to": []string{"other@example.org"}, "cc": []string{}}}},
		{"apply_draft", map[string]any{"account_id": "test", "plan_id": "plan", "content_hash": strings.Repeat("a", 64)}},
		{"get_draft", map[string]any{"account_id": "test", "reference": ref}},
		{"reconcile_draft", map[string]any{"account_id": "test", "plan_id": "plan"}},
	} {
		v, e := s.CallTool(ctx, &mcp.CallToolParams{Name: tc.name, Arguments: tc.args})
		if e != nil || v.IsError {
			raw, _ := json.Marshal(v)
			t.Fatalf("%s: %s %v", tc.name, raw, e)
		}
	}
	for _, name := range []string{"send_mail", "smtp", "expunge"} {
		v, e := s.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: map[string]any{}})
		if e == nil && !v.IsError {
			t.Fatal("unexpected sending/destructive tool")
		}
	}
	s.Close()
	if stderr.Len() != 0 {
		t.Fatal("unexpected stderr")
	}
}
