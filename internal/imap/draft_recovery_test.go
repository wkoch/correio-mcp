package imap

import (
	"context"
	"encoding/json"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/journal"
	"github.com/wkoch/correio-mcp/internal/mail"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func recoveryPlan() mail.DraftPlan {
	p := mail.DraftPlan{PlanID: "draft-crash", AccountID: "work", Sender: "me@example.org", Body: "Texto sintético", MessageID: "draft-crash@example.org"}
	p.ContentHash = draftHash(p)
	return p
}
func TestDraftCrashHelper(t *testing.T) {
	dir := os.Getenv("CORREIO_DRAFT_CRASH_DIR")
	if dir == "" {
		return
	}
	j, e := journal.Open(dir)
	if e != nil {
		os.Exit(24)
	}
	p := recoveryPlan()
	raw, _ := json.Marshal(draftIntent{Plan: p})
	if _, e = j.Plan(journal.Spec{AccountID: "work", ID: p.PlanID, Kind: "draft_plan", Fingerprint: digest(raw), Intent: raw, ExpiresAt: time.Now().Add(time.Minute)}); e != nil {
		os.Exit(25)
	}
	j.Apply(context.Background(), "work", p.PlanID, func(journal.Record) journal.Outcome {
		stage := os.Getenv("CORREIO_DRAFT_CRASH_STAGE")
		if stage != "claimed" {
			out, _ := json.Marshal(mail.DraftResult{PlanID: p.PlanID, State: "uncertain", Stage: stage})
			if e = j.Checkpoint("work", p.PlanID, out); e != nil {
				os.Exit(26)
			}
		}
		os.Exit(23)
		return journal.Outcome{}
	})
	os.Exit(27)
}
func TestDraftCrashRecoveryNeverReappends(t *testing.T) {
	for _, stage := range []string{"claimed", "append_intent", "append_accepted", "mapped", "revision_verified"} {
		t.Run(stage, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "private")
			cmd := exec.Command(os.Args[0], "-test.run=^TestDraftCrashHelper$")
			cmd.Env = append(os.Environ(), "CORREIO_DRAFT_CRASH_DIR="+dir, "CORREIO_DRAFT_CRASH_STAGE="+stage)
			if e := cmd.Run(); e == nil || cmd.ProcessState.ExitCode() != 23 {
				t.Fatal("helper did not stop at checkpoint", e)
			}
			j, e := journal.Open(dir)
			if e != nil {
				t.Fatal(e)
			}
			defer j.Close()
			secrets := &fakeSecrets{}
			s, _ := NewInspector(secrets, Options{Journal: j})
			p := recoveryPlan()
			out, e := s.ApplyDraft(context.Background(), config.Account{ID: "work"}, p.PlanID, p.ContentHash)
			if e != nil || out.State != "uncertain" {
				t.Fatal(out, e)
			}
			if secrets.calls.Load() != 0 {
				t.Fatal("recovery attempted network")
			}
		})
	}
}
