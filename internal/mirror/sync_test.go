package mirror

import (
	"context"
	"errors"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/mail"
	"os"
	"strconv"
	"testing"
	"time"
)

type fakeSource struct {
	items     map[string][]mail.MessageSummary
	validity  uint32
	fail      bool
	bodyCalls int
	hook      func()
}

func (f *fakeSource) ListFolders(context.Context, config.Account, string, int) (mail.FolderPage, error) {
	return mail.FolderPage{Folders: []mail.Folder{{Name: "INBOX", Selectable: true}, {Name: "Sent", Selectable: true}}}, nil
}
func (f *fakeSource) Inventory(ctx context.Context, a config.Account, folder, cursor string, limit int) (InventoryPage, error) {
	if f.hook != nil {
		f.hook()
	}
	if f.fail {
		return InventoryPage{}, errors.New("network private detail")
	}
	if ctx.Err() != nil {
		return InventoryPage{}, ctx.Err()
	}
	start, _ := strconv.Atoi(cursor)
	items := f.items[folder]
	if start > len(items) {
		return InventoryPage{}, ErrIncomplete
	}
	end := min(start+limit, len(items))
	p := InventoryPage{Messages: items[start:end], Validity: f.validity, Complete: end == len(items)}
	if !p.Complete {
		p.Cursor = strconv.Itoa(end)
	}
	return p, nil
}
func (f *fakeSource) GetMessage(ctx context.Context, a config.Account, r mail.Reference, n int) (mail.MessageContent, error) {
	f.bodyCalls++
	return mail.MessageContent{MessageSummary: mail.MessageSummary{Reference: r}, Body: "orbital pending", BodyLimit: n, Truncated: true, Untrusted: true}, nil
}
func setup(t *testing.T) (*Store, *fakeSource) {
	t.Helper()
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	s, e := Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	f := &fakeSource{validity: 1, items: map[string][]mail.MessageSummary{}}
	for i := 1; i <= 3; i++ {
		f.items["INBOX"] = append(f.items["INBOX"], mail.MessageSummary{Reference: mail.Reference{AccountID: "a", Folder: "INBOX", UIDValidity: 1, UID: uint32(i)}, Subject: "orbital", MessageID: "duplicate", InternalDate: time.Date(2000, 1, i, 0, 0, 0, 0, time.UTC), Flags: []string{}})
	}
	f.items["INBOX"][2].MessageID = ""
	return s, f
}
func advance(t *testing.T, s *Store, f *fakeSource, q SyncRequest) Run {
	t.Helper()
	q.AccountID = "a"
	r, e := s.Advance(context.Background(), f, config.Account{ID: "a"}, q)
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func finish(t *testing.T, s *Store, f *fakeSource, q SyncRequest) Run {
	t.Helper()
	r := advance(t, s, f, q)
	for n := 0; r.State == "paused" && r.Error == "" && n < 30; n++ {
		q.RunID = r.ID
		r = advance(t, s, f, q)
	}
	return r
}
func TestSyncResumeIdempotenceFlagsAbsenceAnnotations(t *testing.T) {
	s, f := setup(t)
	ctx := context.Background()
	q := SyncRequest{Folders: []string{"INBOX"}, PageSize: 1, MaxPages: 1}
	r := advance(t, s, f, q)
	if r.State != "paused" || r.Scopes[0].Observed != 1 {
		t.Fatalf("%+v", r)
	}
	p, _ := s.Search(ctx, Query{AccountID: "a"})
	if len(p.Messages) != 0 {
		t.Fatal("partial publication")
	}
	q.RunID = r.ID
	r = finish(t, s, f, q)
	if r.State != "complete" {
		t.Fatalf("%+v", r)
	}
	p, _ = s.Search(ctx, Query{AccountID: "a"})
	if len(p.Messages) != 3 {
		t.Fatal(p)
	}
	local := p.Messages[0].LocalID
	if e := s.Annotate(ctx, "a", local, "pending", "review"); e != nil {
		t.Fatal(e)
	}
	q.RunID = ""
	r = finish(t, s, f, q)
	if r.Scopes[0].Added != 0 || r.Scopes[0].Changed != 0 {
		t.Fatal("not idempotent", r)
	}
	f.items["INBOX"][0].Flags = []string{`\Seen`}
	r = finish(t, s, f, q)
	if r.Scopes[0].Changed != 1 {
		t.Fatal(r)
	}
	p, e := s.Search(ctx, Query{AccountID: "a", Flag: `\Seen`, Before: "2001-01-01"})
	if e != nil || len(p.Messages) != 1 {
		t.Fatal(p, e)
	}
	f.items["INBOX"] = f.items["INBOX"][:1]
	f.fail = true
	r = advance(t, s, f, q)
	if r.Error != "collection_failed" {
		t.Fatal(r)
	}
	p, _ = s.Search(ctx, Query{AccountID: "a"})
	if len(p.Messages) != 3 {
		t.Fatal("network caused absence")
	}
	f.fail = false
	q.RunID = r.ID
	r = finish(t, s, f, q)
	if r.Scopes[0].Absent != 2 {
		t.Fatal(r)
	}
	m, e := s.Get(ctx, "a", local)
	if e != nil || m.Annotations["pending"] != "review" {
		t.Fatal(m, e)
	}
}
func TestUIDValidityAndManualMoveRemainSeparate(t *testing.T) {
	s, f := setup(t)
	ctx := context.Background()
	r := finish(t, s, f, SyncRequest{})
	if r.State != "complete" {
		t.Fatal(r)
	}
	p, _ := s.Search(ctx, Query{AccountID: "a"})
	local := p.Messages[2].LocalID
	s.Annotate(ctx, "a", local, "note", "keep")
	m := f.items["INBOX"][0]
	m.Reference.Folder = "Sent"
	m.Reference.UID = 10
	f.items["Sent"] = []mail.MessageSummary{m}
	f.items["INBOX"] = f.items["INBOX"][1:]
	r = finish(t, s, f, SyncRequest{})
	p, _ = s.Search(ctx, Query{AccountID: "a", Folder: "Sent"})
	if len(p.Messages) != 1 || p.Messages[0].LocalID == local {
		t.Fatal("manual correlation merged identity")
	}
	d, _ := s.Get(ctx, "a", p.Messages[0].LocalID)
	if len(d.Annotations) != 0 || len(d.Relations) == 0 {
		t.Fatal(d)
	}
	f.validity = 2
	for folder, items := range f.items {
		for i := range items {
			items[i].Reference.UIDValidity = 2
		}
		f.items[folder] = items
	}
	r = finish(t, s, f, SyncRequest{})
	if r.State != "complete" {
		t.Fatal(r)
	}
	d, _ = s.Get(ctx, "a", local)
	if d.Annotations["note"] != "keep" {
		t.Fatal(d)
	}
}
func TestBodiesContinueAfterInventoryComplete(t *testing.T) {
	s, f := setup(t)
	q := SyncRequest{BodyPolicy: "missing", MaxBodies: 1}
	r := finish(t, s, f, q)
	q.RunID = r.ID
	advance(t, s, f, q)
	advance(t, s, f, q)
	if f.bodyCalls != 3 {
		t.Fatalf("body progress stopped: %d", f.bodyCalls)
	}
	advance(t, s, f, q)
	if f.bodyCalls != 3 {
		t.Fatal("reread cached body")
	}
	p, e := s.Search(context.Background(), Query{AccountID: "a", Text: "pending", Limit: 1})
	if e != nil || len(p.Messages) != 1 || !p.Messages[0].Truncated || p.NextOffset != 1 {
		t.Fatal(p, e)
	}
}
func TestChangedVerificationAndCancellationPreserveScope(t *testing.T) {
	s, f := setup(t)
	q := SyncRequest{Folders: []string{"INBOX"}, PageSize: 1, MaxPages: 1}
	r := advance(t, s, f, q)
	f.items["INBOX"] = f.items["INBOX"][1:]
	q.RunID = r.ID
	r = finish(t, s, f, q)
	if r.Error != "scope_changed_restart_required" {
		t.Fatal(r)
	}
	p, _ := s.Search(context.Background(), Query{AccountID: "a"})
	if len(p.Messages) != 0 {
		t.Fatal(p)
	}
	if e := s.Abandon(context.Background(), "a", r.ID); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	f.hook = cancel
	q.RunID = ""
	r, e := s.Advance(ctx, f, config.Account{ID: "a"}, SyncRequest{AccountID: "a", Folders: []string{"INBOX"}})
	if e != nil || r.Error != "collection_interrupted" {
		t.Fatal(r, e)
	}
}
func TestConcurrencyAndSearchLimits(t *testing.T) {
	s, f := setup(t)
	r := advance(t, s, f, SyncRequest{MaxPages: 1, PageSize: 1})
	_, e := s.Start(context.Background(), "a", []string{"INBOX"}, "none", 100)
	if !errors.Is(e, ErrBusy) {
		t.Fatal(e)
	}
	if r.ID == "" {
		t.Fatal(r)
	}
	for _, q := range []Query{{AccountID: "a", Limit: 201}, {AccountID: "a", Offset: -1}, {AccountID: "a", Since: "nonsense"}} {
		if _, e = s.Search(context.Background(), q); e == nil {
			t.Fatal(q)
		}
	}
}

func TestConcurrentAdvanceSameRun(t *testing.T) {
	s, f := setup(t)
	r := advance(t, s, f, SyncRequest{MaxPages: 1, PageSize: 1})
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	f.hook = func() { close(entered); <-release; f.hook = nil }
	go func() {
		_, e := s.Advance(context.Background(), f, config.Account{ID: "a"}, SyncRequest{AccountID: "a", RunID: r.ID, MaxPages: 1, PageSize: 1})
		done <- e
	}()
	<-entered
	_, e := s.Advance(context.Background(), f, config.Account{ID: "a"}, SyncRequest{AccountID: "a", RunID: r.ID})
	close(release)
	if !errors.Is(e, ErrBusy) {
		t.Fatal("concurrent run accepted", e)
	}
	if e = <-done; e != nil {
		t.Fatal(e)
	}
}

func TestConversationTargetObservedInLaterFolder(t *testing.T) {
	s, f := setup(t)
	f.items["INBOX"] = f.items["INBOX"][:1]
	f.items["INBOX"][0].MessageID = "reply"
	f.items["INBOX"][0].References = []string{"parent"}
	m := f.items["INBOX"][0]
	m.Reference.Folder = "Sent"
	m.MessageID = "parent"
	m.References = nil
	f.items["Sent"] = []mail.MessageSummary{m}
	r := finish(t, s, f, SyncRequest{})
	if r.State != "complete" {
		t.Fatal(r)
	}
	p, _ := s.Search(context.Background(), Query{AccountID: "a", Folder: "INBOX"})
	local, e := s.Get(context.Background(), "a", p.Messages[0].LocalID)
	if e != nil {
		t.Fatal(e)
	}
	found := false
	for _, rel := range local.Relations {
		if rel.Kind == "reply" && rel.Certainty == "inferred" {
			found = true
		}
	}
	if !found {
		t.Fatal("later conversation parent missing", local)
	}
}

func TestVerifiedResumeSkipsInventory(t *testing.T) {
	s, f := setup(t)
	r := advance(t, s, f, SyncRequest{Folders: []string{"INBOX"}, PageSize: 100, MaxPages: 1})
	if err := s.verifyPage(context.Background(), r.ID, "INBOX", InventoryPage{Messages: f.items["INBOX"], Validity: 1, Complete: true}); err != nil {
		t.Fatal(err)
	}
	f.fail = true
	r = advance(t, s, f, SyncRequest{RunID: r.ID, MaxPages: 1})
	if r.State != "complete" {
		t.Fatalf("verified checkpoint re-read inventory: %+v", r)
	}
}
