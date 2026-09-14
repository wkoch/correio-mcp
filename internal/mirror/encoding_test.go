package mirror

import (
	"strings"
	"testing"
)

func TestSyncTextEncodingResume(t *testing.T) {
	for _, subject := range []string{"ação válida", "isolado \xff", "consecutivo \xff\xfe", "real �"} {
		t.Run(subject, func(t *testing.T) {
			s, f := setup(t)
			m := &f.items["INBOX"][0]
			m.Subject = subject
			m.MessageID = "id\xff"
			m.From = []string{"from\xfe"}
			m.To = []string{"to\xff"}
			m.Cc = []string{"cc\xfe"}
			m.InReplyTo = []string{"reply\xff"}
			m.References = []string{"ref\xfe"}
			m.Flags = []string{"flag\xff"}
			r := advance(t, s, f, SyncRequest{Folders: []string{"INBOX"}, MaxPages: 1})
			dir := s.dir
			s.Close()
			reopened, err := Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			r = finish(t, reopened, f, SyncRequest{RunID: r.ID, MaxPages: 1})
			if r.State != "complete" {
				t.Fatalf("state=%s error=%s", r.State, r.Error)
			}
		})
	}
}

func TestSyncDifferentInvalidBytesDetected(t *testing.T) {
	s, f := setup(t)
	f.items["INBOX"][0].Subject = "private\xff"
	r := advance(t, s, f, SyncRequest{Folders: []string{"INBOX"}, MaxPages: 1})
	f.items["INBOX"][0].Subject = "private\xfe"
	r = finish(t, s, f, SyncRequest{RunID: r.ID, MaxPages: 1})
	if r.State != "paused" || r.Diagnostic == nil || r.Diagnostic.Field != "subject" {
		t.Fatalf("%+v", r)
	}
	if strings.Contains(r.Error, "private") {
		t.Fatal("leaked header")
	}
}

func TestLegacyStagingRequiresRecollection(t *testing.T) {
	s, f := setup(t)
	r := advance(t, s, f, SyncRequest{Folders: []string{"INBOX"}, MaxPages: 1})
	m := f.items["INBOX"][0]
	// Simulate JSON written by the previous release, with no original-byte evidence.
	if _, err := s.db.Exec("UPDATE staging SET summary=? WHERE run=? AND key=?", encode(m), r.ID, key(m.Reference)); err != nil {
		t.Fatal(err)
	}
	r = finish(t, s, f, SyncRequest{RunID: r.ID, MaxPages: 1})
	if r.State != "paused" || r.Diagnostic == nil || r.Diagnostic.Field != "stored_summary_encoding" {
		t.Fatalf("%+v", r)
	}
	advance(t, s, f, SyncRequest{RunID: r.ID, Abandon: true})
	r = finish(t, s, f, SyncRequest{Folders: []string{"INBOX"}, MaxPages: 1})
	if r.State != "complete" {
		t.Fatalf("%+v", r)
	}
}
