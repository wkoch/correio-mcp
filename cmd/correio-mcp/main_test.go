//go:build darwin && cgo

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wkoch/correio-mcp/internal/config"
)

func TestBinaryStdio(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	binary := filepath.Join(t.TempDir(), "correio-mcp")
	build := exec.CommandContext(ctx, "go", "build", "-o", binary, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	if out, err := exec.CommandContext(ctx, binary, "version").Output(); err != nil || string(out) != "correio-mcp 0.2.0\n" {
		t.Fatalf("version: %q %v", out, err)
	}
	invalid := exec.CommandContext(ctx, binary, "serve", "--password", "synthetic-secret")
	if out, err := invalid.CombinedOutput(); err == nil || bytes.Contains(out, []byte("synthetic-secret")) {
		t.Fatalf("invalid arguments: %q %v", out, err)
	}
	dir := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Limits: config.DefaultLimits(), Accounts: []config.Account{{ID: "synthetic", Host: "imap.example.test", Port: 993, Username: "synthetic", Email: "synthetic@example.test", CredentialRef: "synthetic"}}}
	raw, _ := json.Marshal(cfg)
	if err := os.WriteFile(filepath.Join(dir, "config.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	connect := func() *mcp.ClientSession {
		command := exec.CommandContext(ctx, binary, "--data-dir", dir, "serve")
		command.Stderr = &stderr
		client := mcp.NewClient(&mcp.Implementation{Name: "cli-test"}, nil)
		session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return session
	}
	session := connect()
	defer session.Close()
	listed, err := session.ListTools(ctx, nil)
	if err != nil || len(listed.Tools) != 16 {
		t.Fatalf("tools: %+v %v", listed, err)
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "plan_moves", Arguments: map[string]any{"account_id": "synthetic", "items": []any{map[string]any{"reference": map[string]any{"account_id": "synthetic", "folder": "INBOX", "uid_validity": 7, "uid": 2}, "destination": "Archive"}}}})
	if err != nil || result.IsError {
		t.Fatalf("plan: %+v %v", result, err)
	}
	raw, _ = json.Marshal(result.StructuredContent)
	var plan struct {
		Data struct {
			PlanID string `json:"plan_id"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &plan) != nil || plan.Data.PlanID == "" {
		t.Fatal("missing plan id")
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	session = connect()
	defer session.Close()
	result, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "operation_status", Arguments: map[string]any{"account_id": "synthetic", "plan_id": plan.Data.PlanID}})
	if err != nil || result.IsError {
		t.Fatalf("status: %+v %v", result, err)
	}
	raw, _ = json.Marshal(result.StructuredContent)
	var status struct {
		Data struct {
			State string `json:"state"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &status) != nil || status.Data.State != "planned" {
		t.Fatal("plan did not survive executable restart")
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr: %q", stderr.String())
	}
}
