package journal

import (
	"context"
	"encoding/json"
	"github.com/wkoch/correio-mcp/internal/mail"
	"path/filepath"
	"testing"
	"time"
)

func TestConfirmedMoveEvidenceExcludesUncertain(t *testing.T) {
	s, e := Open(filepath.Join(t.TempDir(), "private"))
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	p := spec()
	p.Kind = "move_plan"
	dest := mail.Reference{AccountID: "test", Folder: "Archive", UIDValidity: 8, UID: 4}
	result := mail.MovesResult{OperationID: p.ID, Items: []mail.MoveResult{{Reference: mail.Reference{AccountID: "test", Folder: "INBOX", UIDValidity: 7, UID: 2}, Destination: &dest, Status: "succeeded"}, {Reference: mail.Reference{AccountID: "test", Folder: "INBOX", UIDValidity: 7, UID: 3}, Destination: &dest, Status: "uncertain"}}}
	raw, _ := json.Marshal(result)
	p.ExpiresAt = time.Now().Add(time.Hour)
	if _, e = s.Plan(p); e != nil {
		t.Fatal(e)
	}
	_, e = s.Apply(context.Background(), p.AccountID, p.ID, func(Record) Outcome { return Outcome{State: "uncertain", Result: raw} })
	if e != nil {
		t.Fatal(e)
	}
	got, e := s.ConfirmedMoves("test")
	if e != nil || len(got) != 1 || len(got[0].Items) != 1 || got[0].Items[0].Reference.UID != 2 {
		t.Fatal(got, e)
	}
	got, e = s.ConfirmedMoves("other")
	if e != nil || len(got) != 0 {
		t.Fatal("cross account evidence", got, e)
	}
}
