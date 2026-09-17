package mirror

import (
	"context"
	"errors"
	"github.com/wkoch/correio-mcp/internal/mail"
	"testing"
)

func TestAggregateFilteredOccurrences(t *testing.T) {
	s, f := setup(t)
	f.items["INBOX"][0].From = []string{"Alice@example.test", "alice@example.test", "bob@example.test"}
	f.items["INBOX"][1].From = []string{"alice@example.test"}
	f.items["INBOX"][2].Subject = "other"
	finish(t, s, f, SyncRequest{})
	if err := s.PutContent(context.Background(), mail.MessageContent{MessageSummary: f.items["INBOX"][0], Body: "evidence"}); err != nil {
		t.Fatal(err)
	}
	q := AggregateQuery{Query: Query{AccountID: "a", Text: "orbital", Limit: 1}, GroupBy: "sender"}
	p, err := s.Aggregate(context.Background(), q)
	if err != nil || p.Total != 2 || p.ImportedBodies != 1 || p.PendingBodies != 1 || len(p.Groups) != 1 || p.Groups[0].Value != "alice@example.test" || p.Groups[0].Count != 2 || p.NextOffset != 1 {
		t.Fatalf("%+v %v", p, err)
	}
	q.Offset = p.NextOffset
	p, err = s.Aggregate(context.Background(), q)
	if err != nil || p.Total != 2 || len(p.Groups) != 1 || p.Groups[0].Value != "bob@example.test" || p.Groups[0].Count != 1 || p.NextOffset != 0 {
		t.Fatalf("%+v %v", p, err)
	}
	for _, group := range []string{"", "folder", "day", "month"} {
		p, err = s.Aggregate(context.Background(), AggregateQuery{Query: Query{AccountID: "a", Since: "2000-01-02", Before: "2000-01-03"}, GroupBy: group})
		if err != nil || p.Total != 1 {
			t.Fatalf("%s: %+v %v", group, p, err)
		}
	}
	p, err = s.Aggregate(context.Background(), AggregateQuery{Query: Query{AccountID: "other"}})
	if err != nil || p.Total != 0 {
		t.Fatalf("isolation: %+v %v", p, err)
	}
	for _, q := range []AggregateQuery{{Query: Query{AccountID: "a"}, GroupBy: "sql"}, {Query: Query{AccountID: "a", Since: "invalid"}}, {Query: Query{AccountID: "a", Limit: 201}}} {
		if _, err = s.Aggregate(context.Background(), q); !errors.Is(err, ErrInput) {
			t.Fatal(q, err)
		}
	}
}

func TestAggregateMatchesSearchFiltersAndAbsence(t *testing.T) {
	s, f := setup(t)
	f.items["INBOX"][0].From = []string{"alice@example.test"}
	f.items["INBOX"][0].To = []string{"team@example.test"}
	f.items["INBOX"][0].Flags = []string{"\\Seen"}
	finish(t, s, f, SyncRequest{})
	ctx := context.Background()
	if err := s.PutContent(ctx, mail.MessageContent{MessageSummary: f.items["INBOX"][0], Body: "unique evidence"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("UPDATE occurrences SET present=0 WHERE uid=3"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []Query{
		{AccountID: "a"}, {AccountID: "a", IncludeAbsent: true}, {AccountID: "a", From: "ALICE@example.test"},
		{AccountID: "a", Recipient: "team@example.test"}, {AccountID: "a", Flag: "\\Seen"},
		{AccountID: "a", BodyState: "pending"}, {AccountID: "a", BodyState: "imported"},
		{AccountID: "a", Text: "unique evidence"}, {AccountID: "a", Folder: "missing"},
	} {
		search, e := s.Search(ctx, q)
		if e != nil {
			t.Fatal(e)
		}
		agg, e := s.Aggregate(ctx, AggregateQuery{Query: q, GroupBy: "folder"})
		if e != nil || agg.Total != int64(len(search.Messages)) {
			t.Fatalf("%+v: %+v %v", q, agg, e)
		}
	}
	p, e := s.Aggregate(ctx, AggregateQuery{Query: Query{AccountID: "a"}, GroupBy: "sender"})
	if e != nil || len(p.Groups) != 2 || p.Groups[0].Value != "" || p.Groups[0].Count != 1 {
		t.Fatalf("missing sender: %+v %v", p, e)
	}
}

func TestAggregateTotalExceedsSearchPage(t *testing.T) {
	s, f := setup(t)
	base := f.items["INBOX"][0]
	f.items["INBOX"] = nil
	for i := 1; i <= 250; i++ {
		m := base
		m.Reference.UID = uint32(i)
		f.items["INBOX"] = append(f.items["INBOX"], m)
	}
	finish(t, s, f, SyncRequest{})
	p, err := s.Aggregate(context.Background(), AggregateQuery{Query: Query{AccountID: "a", Limit: 1}, GroupBy: "folder"})
	if err != nil || p.Total != 250 || len(p.Groups) != 1 || p.Groups[0].Count != 250 {
		t.Fatalf("%+v %v", p, err)
	}
}
