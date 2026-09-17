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
