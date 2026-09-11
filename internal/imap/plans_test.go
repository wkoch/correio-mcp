package imap

import (
	"context"
	"errors"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/journal"
	"github.com/wkoch/correio-mcp/internal/mail"
	"testing"
	"time"
)

func TestPersistentMovePlans(t *testing.T) {
	secrets := &fakeSecrets{}
	options := writeOptions(t)
	s, _ := NewInspector(secrets, options)
	a := config.Account{ID: "test", Host: "imap.example.org", Port: 993, Username: "test", Email: "test@example.org", CredentialRef: "test"}
	items := []mail.MoveItem{{Reference: mail.Reference{AccountID: a.ID, Folder: "INBOX", UIDValidity: 7, UID: 2}, Destination: "Projetos/Ç"}}
	p, err := s.PlanMoves(context.Background(), a, items)
	if err != nil {
		t.Fatal(err)
	}
	if p.PlanID == "" || !p.ExpiresAt.After(time.Now()) || len(p.Warnings) == 0 {
		t.Fatalf("%+v", p)
	}
	p.Items[0].Destination = "mutated"
	status, err := s.OperationStatus(context.Background(), a, p.PlanID)
	if err != nil || status.State != "planned" || status.Plan.Items[0].Destination != "Projetos/Ç" {
		t.Fatalf("%+v %v", status, err)
	}
	if _, err := s.OperationStatus(context.Background(), config.Account{ID: "other"}, p.PlanID); !errors.Is(err, journal.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := s.PlanMoves(context.Background(), a, append(items, items[0])); err == nil {
		t.Fatal("duplicate accepted")
	}
	items[0].Destination = "INBOX"
	if _, err := s.PlanMoves(context.Background(), a, items); err == nil {
		t.Fatal("same folder accepted")
	}
	if secrets.calls.Load() != 0 {
		t.Fatal("plan accessed credentials")
	}
}
