package mirror

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/mail"
)

type failingBodies struct {
	hook func()
	all  bool
	*fakeSource
	failure error
	calls   int
}

func (f *failingBodies) GetMessage(ctx context.Context, a config.Account, ref mail.Reference, n int) (mail.MessageContent, error) {
	if f.hook != nil {
		f.hook()
	}
	if (ref.UID == 2 || f.all) && f.failure != nil {
		f.calls++
		return mail.MessageContent{}, f.failure
	}
	return f.fakeSource.GetMessage(ctx, a, ref, n)
}
func TestBodyFailureDoesNotBlockQueue(t *testing.T) {
	s, f := setup(t)
	r := finish(t, s, f, SyncRequest{BodyPolicy: "missing"})
	src := &failingBodies{fakeSource: f, failure: errors.New("private error")}
	r, e := s.Advance(context.Background(), src, config.Account{ID: "a"}, SyncRequest{AccountID: "a", RunID: r.ID, MaxBodies: 3})
	if e != nil {
		t.Fatal(e)
	}
	if f.bodyCalls != 2 {
		t.Fatalf("valid bodies imported=%d, want 2; run error=%s", f.bodyCalls, r.Error)
	}
}

func TestBodyFailurePersistsAndExplicitRetryClears(t *testing.T) {
	s, f := setup(t)
	r := finish(t, s, f, SyncRequest{BodyPolicy: "missing"})
	src := &failingBodies{fakeSource: f, failure: &mail.ReadFailure{Code: "invalid_mime", Message: "private error"}}
	ctx := context.Background()
	q := SyncRequest{AccountID: "a", RunID: r.ID, MaxBodies: 3}
	run := func() Run {
		t.Helper()
		r, e := s.Advance(ctx, src, config.Account{ID: "a"}, q)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	r = run()
	if r.ImportedBodies != 2 || r.FailedBodies != 1 || r.PendingBodies != 0 || r.Error != "" || len(r.BodyFailures) != 1 {
		t.Fatalf("unexpected counts/diagnostic: %+v", r)
	}
	b := r.BodyFailures[0]
	if b.Reference.UID != 2 || b.Code != "invalid_mime" || b.Phase != "body_import" || b.Attempts != 1 {
		t.Fatalf("%+v", b)
	}
	dir := s.dir
	s.Close()
	var e error
	s, e = Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	r = run()
	if src.calls != 1 || r.FailedBodies != 1 {
		t.Fatal("failed occurrence retried implicitly")
	}
	page, e := s.Search(ctx, Query{AccountID: "a", BodyState: "failed", Limit: 1})
	if e != nil || len(page.Messages) != 1 || page.Messages[0].Reference.UID != 2 || page.Messages[0].HasBody || page.Messages[0].BodyErrorCode != "invalid_mime" {
		t.Fatalf("%+v %v", page, e)
	}
	src.failure = nil
	q.RetryBodyFailures = true
	r = run()
	if r.ImportedBodies != 3 || r.FailedBodies != 0 || r.PendingBodies != 0 || len(r.BodyFailures) != 0 {
		t.Fatalf("%+v", r)
	}
	page, e = s.Search(ctx, Query{AccountID: "a", Text: "orbital", BodyState: "imported"})
	if e != nil || len(page.Messages) != 3 {
		t.Fatalf("FTS content missing: %+v %v", page, e)
	}
}

func TestTransientBodyRetriesAreBoundedAcrossCalls(t *testing.T) {
	for _, failure := range []error{context.DeadlineExceeded, &mail.ReadFailure{Code: "connection_failed", Message: "private", Retryable: true}} {
		t.Run(failure.Error(), func(t *testing.T) {
			s, f := setup(t)
			r := finish(t, s, f, SyncRequest{BodyPolicy: "missing"})
			src := &failingBodies{fakeSource: f, failure: failure}
			for i := 0; i < 6; i++ {
				var e error
				r, e = s.Advance(context.Background(), src, config.Account{ID: "a"}, SyncRequest{AccountID: "a", RunID: r.ID, MaxBodies: 3})
				if e != nil {
					t.Fatal(e)
				}
				if i < 2 && (r.PendingBodies != 1 || r.FailedBodies != 0) {
					t.Fatalf("retry state: %+v", r)
				}
			}
			if src.calls != 3 || r.ImportedBodies != 2 || r.FailedBodies != 1 || r.PendingBodies != 0 {
				t.Fatalf("unbounded retry: calls=%d %+v", src.calls, r)
			}
		})
	}
}

func TestBodySchemaUpgradePreservesContentAndAnnotations(t *testing.T) {
	s, f := setup(t)
	r := finish(t, s, f, SyncRequest{BodyPolicy: "missing", MaxBodies: 3})
	p, e := s.Search(context.Background(), Query{AccountID: "a"})
	if e != nil {
		t.Fatal(e)
	}
	local := p.Messages[0].LocalID
	if _, e = s.db.Exec("INSERT INTO annotations VALUES(?,?,?)", local, "test", "synthetic"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.db.Exec("DROP TABLE body_failures; PRAGMA user_version=1"); e != nil {
		t.Fatal(e)
	}
	dir := s.dir
	s.Close()
	s, e = Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	r, e = s.Status(context.Background(), "a", r.ID)
	if e != nil || r.ImportedBodies != 3 {
		t.Fatalf("%+v %v", r, e)
	}
	m, e := s.Get(context.Background(), "a", local)
	if e != nil || m.Annotations["test"] != "synthetic" || len(m.Contents) == 0 {
		t.Fatalf("lost local data: %v", e)
	}
}

func TestBodyTimeoutPhaseAndReference(t *testing.T) {
	s, f := setup(t)
	r := finish(t, s, f, SyncRequest{BodyPolicy: "missing"})
	ctx, cancel := context.WithCancel(context.Background())
	src := &failingBodies{fakeSource: f, all: true, failure: context.Canceled, hook: cancel}
	r, e := s.Advance(ctx, src, config.Account{ID: "a"}, SyncRequest{AccountID: "a", RunID: r.ID, MaxBodies: 3})
	if e != nil {
		t.Fatal(e)
	}
	if r.Error != "body_import_interrupted" || len(r.BodyFailures) != 1 || r.BodyFailures[0].Reference.Folder != "INBOX" || r.BodyFailures[0].Attempts != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestBodyFailureDiagnosticsPaginationAndRedaction(t *testing.T) {
	s, f := setup(t)
	f.items["INBOX"] = nil
	for i := 1; i <= 205; i++ {
		f.items["INBOX"] = append(f.items["INBOX"], mail.MessageSummary{Reference: mail.Reference{AccountID: "a", Folder: "INBOX", UIDValidity: 1, UID: uint32(i)}})
	}
	r := finish(t, s, f, SyncRequest{BodyPolicy: "missing", PageSize: 200, MaxPages: 20})
	src := &failingBodies{fakeSource: f, all: true, failure: errors.New("private message contents")}
	for i := 0; i < 3; i++ {
		var e error
		r, e = s.Advance(context.Background(), src, config.Account{ID: "a"}, SyncRequest{AccountID: "a", RunID: r.ID, MaxBodies: 100})
		if e != nil {
			t.Fatal(e)
		}
	}
	if r.FailedBodies != 205 || !r.BodyFailuresTruncated || len(r.BodyFailures) != 200 {
		t.Fatalf("incorrect bounded diagnostics")
	}
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), "private") {
		t.Fatal("raw error leaked")
	}
	total, offset := 0, 0
	for {
		p, e := s.Search(context.Background(), Query{AccountID: "a", BodyState: "failed", Offset: offset, Limit: 50})
		if e != nil {
			t.Fatal(e)
		}
		total += len(p.Messages)
		if p.NextOffset == 0 {
			break
		}
		offset = p.NextOffset
	}
	if total != 205 {
		t.Fatalf("inaccessible failures: %d", total)
	}
}
