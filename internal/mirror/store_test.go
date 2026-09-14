package mirror

import (
	"context"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/mail"
	"os"
	"testing"
)

func TestPublishAtomicAndPrivate(t *testing.T) {
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	s, e := Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	ctx := context.Background()
	r, e := s.Start(ctx, "a", []string{"INBOX"}, "none", 1024)
	if e != nil {
		t.Fatal(e)
	}
	m := mail.MessageSummary{Reference: mail.Reference{AccountID: "a", Folder: "INBOX", UIDValidity: 1, UID: 1}, Subject: "project eclipse"}
	if e = s.Stage(ctx, r.ID, "INBOX", []mail.MessageSummary{m}, "", 1, false); e != nil {
		t.Fatal(e)
	}
	p, e := s.Search(ctx, Query{AccountID: "a", Text: "eclipse"})
	if e != nil || len(p.Messages) != 0 {
		t.Fatalf("staging leaked: %+v %v", p, e)
	}
	if e = s.Publish(ctx, r.ID, "INBOX"); e == nil {
		t.Fatal("incomplete scope published")
	}
	if e = s.Stage(ctx, r.ID, "INBOX", nil, "", 1, true); e != nil {
		t.Fatal(e)
	}
	if e = s.Publish(ctx, r.ID, "INBOX"); e == nil {
		t.Fatal("unverified collection published")
	}
	if e = s.verifyPage(ctx, r.ID, "INBOX", InventoryPage{Messages: []mail.MessageSummary{m}, Validity: 1, Complete: true}); e != nil {
		t.Fatal(e)
	}
	if e = s.Publish(ctx, r.ID, "INBOX"); e != nil {
		t.Fatal(e)
	}
	p, e = s.Search(ctx, Query{AccountID: "a", Text: "eclipse"})
	if e != nil || len(p.Messages) != 1 {
		t.Fatalf("missing publication: %+v %v", p, e)
	}
}

func TestRejectUnsafePathsAndRestart(t *testing.T) {
	dir := t.TempDir()
	if _, e := Open(dir); e == nil {
		t.Fatal("accepted public directory")
	}
	os.Chmod(dir, 0700)
	s, e := Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Start(context.Background(), "a", []string{"INBOX"}, "none", 1024)
	if e != nil {
		t.Fatal(e)
	}
	s.Close()
	s, e = Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	loaded, e := s.Status(context.Background(), "a", r.ID)
	if e != nil || loaded.ID != r.ID {
		t.Fatal(loaded, e)
	}
	st, e := os.Stat(dir + "/mirror.sqlite3")
	if e != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, e)
	}
	os.Chmod(dir+"/mirror.sqlite3", 0644)
	if another, e := Open(dir); e == nil {
		another.Close()
		t.Fatal("accepted public database")
	}
}
func TestKnownMoveBeforeDestinationSync(t *testing.T) {
	s, f := setup(t)
	ctx := context.Background()
	finish(t, s, f, SyncRequest{})
	before, _ := s.Search(ctx, Query{AccountID: "a", Folder: "INBOX"})
	sourceID := ""
	for _, h := range before.Messages {
		if h.Reference.UID == 1 {
			sourceID = h.LocalID
		}
	}
	s.Annotate(ctx, "a", sourceID, "pending", "keep")
	old := f.items["INBOX"][0].Reference
	dest := old
	dest.Folder = "Sent"
	dest.UID = 20
	if e := s.RecordMove(ctx, old, dest, "operation-1"); e != nil {
		t.Fatal(e)
	}
	m := f.items["INBOX"][0]
	m.Reference = dest
	f.items["Sent"] = []mail.MessageSummary{m}
	f.items["INBOX"] = f.items["INBOX"][1:]
	finish(t, s, f, SyncRequest{})
	p, _ := s.Search(ctx, Query{AccountID: "a", Folder: "Sent"})
	local, e := s.Get(ctx, "a", p.Messages[0].LocalID)
	if e != nil {
		t.Fatal(e)
	}
	if local.LocalID != sourceID || local.Annotations["pending"] != "keep" {
		t.Fatal("verified move lost stable identity", local)
	}
	verified := false
	for _, r := range local.Relations {
		if r.Kind == "move" && r.Certainty == "verified" {
			verified = true
		}
	}
	if !verified {
		t.Fatal("COPYUID evidence lost before destination inventory")
	}
}

func TestAccountReconfigurationCannotReuseIdentities(t *testing.T) {
	s, f := setup(t)
	ctx := context.Background()
	a := config.Account{ID: "a", Host: "first.example.test", Username: "first"}
	_, e := s.Advance(ctx, f, a, SyncRequest{AccountID: "a"})
	if e != nil {
		t.Fatal(e)
	}
	a.Host = "other.example.test"
	if _, e = s.Advance(ctx, f, a, SyncRequest{AccountID: "a"}); e == nil {
		t.Fatal("remote identity reused after configuration change")
	}
}

func TestPublishRollbackPreservesIndexAndCheckpoint(t *testing.T) {
	s, f := setup(t)
	ctx := context.Background()
	first := finish(t, s, f, SyncRequest{Folders: []string{"INBOX"}})
	f.items["INBOX"][0].Subject = "changed subject"
	if _, e := s.db.Exec(`CREATE TRIGGER fail_publish BEFORE UPDATE ON scopes WHEN NEW.published=1 BEGIN SELECT RAISE(ABORT,'injected'); END`); e != nil {
		t.Fatal(e)
	}
	r := advance(t, s, f, SyncRequest{Folders: []string{"INBOX"}})
	if r.Error == "" {
		t.Fatal("expected publication failure")
	}
	p, e := s.Search(ctx, Query{AccountID: "a", Text: "orbital"})
	if e != nil || len(p.Messages) != 3 {
		t.Fatal("FTS changed despite rollback", p, e)
	}
	var checkpoint string
	s.db.QueryRow("SELECT checkpoint FROM folders WHERE account='a' AND name='INBOX'").Scan(&checkpoint)
	if checkpoint != first.ID {
		t.Fatal("checkpoint advanced")
	}
	if r.Error != "publication_failed" || !r.Scopes[0].Verified {
		t.Fatal(r)
	}
	if _, err := s.db.Exec("DROP TRIGGER fail_publish"); err != nil {
		t.Fatal(err)
	}
	f.fail = true
	r = advance(t, s, f, SyncRequest{RunID: r.ID, MaxPages: 1})
	if r.State != "complete" {
		t.Fatal(r)
	}
	again := advance(t, s, f, SyncRequest{RunID: r.ID, MaxPages: 1})
	if len(again.Differences) != len(r.Differences) {
		t.Fatal("duplicated changes")
	}
}
func TestResumeAfterDatabaseReopen(t *testing.T) {
	s, f := setup(t)
	r := advance(t, s, f, SyncRequest{PageSize: 1, MaxPages: 1})
	dir := s.dir
	s.Close()
	next, e := Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer next.Close()
	r = finish(t, next, f, SyncRequest{RunID: r.ID, PageSize: 1, MaxPages: 1})
	if r.State != "complete" {
		t.Fatal(r)
	}
}

func TestRecoverRunIDAfterLostInitialResponse(t *testing.T) {
	s, f := setup(t)
	r := advance(t, s, f, SyncRequest{MaxPages: 1, PageSize: 1})
	latest, e := s.Status(context.Background(), "a", "")
	if e != nil || latest.ID != r.ID {
		t.Fatal("cannot recover lost run ID", latest, e)
	}
}
