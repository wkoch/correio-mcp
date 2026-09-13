package mirror

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/wkoch/correio-mcp/internal/mail"
)

func TestSyncDatesSurviveReopen(t *testing.T) {
	for _, zone := range []string{"+0000", "GMT", "UTC", "-0300", "+0530"} {
		t.Run(zone, func(t *testing.T) {
			s, f := setup(t)
			offset := 0
			if zone == "-0300" {
				offset = -3 * 3600
			}
			if zone == "+0530" {
				offset = 19800
			}
			date := time.Date(2023, 5, 22, 21, 19, 37, 123, time.FixedZone(zone, offset))
			if zone == "UTC" {
				date = date.UTC()
			}
			for i := range f.items["INBOX"] {
				f.items["INBOX"][i].Date = date
				f.items["INBOX"][i].InternalDate = date
			}
			r := advance(t, s, f, SyncRequest{Folders: []string{"INBOX"}, PageSize: 3, MaxPages: 1})
			if !r.Scopes[0].Complete || r.Scopes[0].Published {
				t.Fatal(r)
			}
			dir := s.dir
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			r = finish(t, reopened, f, SyncRequest{RunID: r.ID, PageSize: 1, MaxPages: 1})
			if r.State != "complete" || r.Error != "" || !r.Scopes[0].Published {
				t.Fatalf("unchanged dates rejected: %+v", r)
			}
		})
	}
}

func TestSyncSummaryChangesBlockPublication(t *testing.T) {
	mutations := map[string]func(*mail.MessageSummary){
		"date":          func(m *mail.MessageSummary) { m.Date = m.Date.Add(time.Second) },
		"internal_date": func(m *mail.MessageSummary) { m.InternalDate = m.InternalDate.Add(time.Second) },
		"subject":       func(m *mail.MessageSummary) { m.Subject = "private changed subject" },
		"message_id":    func(m *mail.MessageSummary) { m.MessageID = "private-id" },
		"from":          func(m *mail.MessageSummary) { m.From = []string{"private@example.test"} },
		"to":            func(m *mail.MessageSummary) { m.To = []string{"private@example.test"} },
		"cc":            func(m *mail.MessageSummary) { m.Cc = []string{"private@example.test"} },
		"in_reply_to":   func(m *mail.MessageSummary) { m.InReplyTo = []string{"private-id"} },
		"references":    func(m *mail.MessageSummary) { m.References = []string{"private-id"} },
		"flags":         func(m *mail.MessageSummary) { m.Flags = []string{"\\Seen"} },
		"reference":     func(m *mail.MessageSummary) { m.Reference.UID = 100 },
	}
	for field, mutate := range mutations {
		t.Run(field, func(t *testing.T) {
			s, f := setup(t)
			r := advance(t, s, f, SyncRequest{Folders: []string{"INBOX"}, PageSize: 3, MaxPages: 1})
			original := f.items["INBOX"][0]
			mutate(&f.items["INBOX"][0])
			r = finish(t, s, f, SyncRequest{RunID: r.ID})
			if r.Error != "scope_changed_restart_required" || r.Scopes[0].Published {
				t.Fatal(r)
			}
			dir := s.dir
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			r, err = reopened.Status(context.Background(), "a", r.ID)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(r)
			if strings.Contains(string(raw), "private") {
				t.Fatalf("leaked content: %s", raw)
			}
			var result struct {
				Diagnostic *struct {
					Field     string         `json:"field"`
					Reference mail.Reference `json:"reference"`
				} `json:"diagnostic"`
			}
			if err := json.Unmarshal(raw, &result); err != nil {
				t.Fatal(err)
			}
			if result.Diagnostic == nil || result.Diagnostic.Field != field || result.Diagnostic.Reference != f.items["INBOX"][0].Reference {
				t.Fatalf("missing safe diagnostic: %s", raw)
			}
			f.items["INBOX"][0] = original
			r = finish(t, reopened, f, SyncRequest{RunID: r.ID})
			if r.State != "complete" || r.Error != "" || r.Diagnostic != nil {
				t.Fatalf("failed recovery: %+v", r)
			}
		})
	}
}
