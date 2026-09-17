package mirror

import (
	"context"
	"encoding/json"
	"github.com/wkoch/correio-mcp/internal/mail"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCompactSearchEvidenceAndExpansion(t *testing.T) {
	s, f := setup(t)
	f.items["INBOX"][0].To = []string{strings.Repeat("recipient", 100)}
	f.items["INBOX"][0].References = []string{strings.Repeat("reference", 100)}
	finish(t, s, f, SyncRequest{})
	body := strings.Repeat("irrelevante ", 200) + "renovação contratual aprovada " + strings.Repeat("final ", 200)
	if err := s.PutContent(context.Background(), mail.MessageContent{MessageSummary: f.items["INBOX"][0], Body: body, Truncated: true, BodyLimit: 65536}); err != nil {
		t.Fatal(err)
	}
	q := Query{AccountID: "a", Text: "renovacao", Compact: true}
	p, err := s.Search(context.Background(), q)
	if err != nil || len(p.CompactMessages) != 1 || len(p.Messages) != 0 {
		t.Fatalf("%+v %v", p, err)
	}
	h := p.CompactMessages[0]
	if !strings.Contains(h.Snippet, "renovação") || len([]rune(h.Snippet)) > 320 || !utf8.ValidString(h.Snippet) || h.BodyState != "imported" || !h.Truncated || h.Reference != f.items["INBOX"][0].Reference {
		t.Fatalf("%+v", h)
	}
	expanded, err := s.Get(context.Background(), "a", h.LocalID)
	if err != nil || len(expanded.Contents) != 1 || expanded.Contents[0].Body != body {
		t.Fatalf("expansion: %+v %v", expanded, err)
	}
	compact, _ := json.Marshal(p)
	q.Compact = false
	full, err := s.Search(context.Background(), q)
	raw, _ := json.Marshal(full)
	t.Logf("synthetic search response bytes: compact=%d full=%d", len(compact), len(raw))
	if err != nil || len(full.Messages) != 1 || len(compact) >= len(raw) || strings.Contains(string(compact), "references") || strings.Contains(string(compact), "recipient") {
		t.Fatalf("compact=%d full=%d %v", len(compact), len(raw), err)
	}
	p, err = s.Search(context.Background(), Query{AccountID: "a", Text: "orbital", Compact: true, Limit: 1})
	if err != nil || len(p.CompactMessages) != 1 || p.CompactMessages[0].BodyState != "pending" || p.NextOffset != 1 {
		t.Fatalf("%+v %v", p, err)
	}
	p, err = s.Search(context.Background(), Query{AccountID: "other", Compact: true})
	if err != nil || len(p.CompactMessages) != 0 {
		t.Fatalf("isolation: %+v %v", p, err)
	}
}

func TestCompactSearchBudgetPagination(t *testing.T) {
	s, f := setup(t)
	base := f.items["INBOX"][0]
	f.items["INBOX"] = nil
	for i := 1; i <= 80; i++ {
		m := base
		m.Reference.UID = uint32(i)
		m.Subject = strings.Repeat("á", 500)
		m.From = []string{strings.Repeat("x", 500)}
		f.items["INBOX"] = append(f.items["INBOX"], m)
	}
	finish(t, s, f, SyncRequest{})
	seen := map[uint32]bool{}
	q := Query{AccountID: "a", Compact: true, Limit: 200}
	for {
		p, err := s.Search(context.Background(), q)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(p.CompactMessages)
		if len(raw) > 16*1024 || len(p.CompactMessages) == 0 {
			t.Fatalf("budget %d items %d", len(raw), len(p.CompactMessages))
		}
		for _, h := range p.CompactMessages {
			if seen[h.Reference.UID] || !h.PreviewTruncated {
				t.Fatalf("duplicate/unmarked %+v", h)
			}
			seen[h.Reference.UID] = true
		}
		if p.NextOffset == 0 {
			break
		}
		if p.NextOffset <= q.Offset {
			t.Fatal("no progress")
		}
		q.Offset = p.NextOffset
	}
	if len(seen) != 80 {
		t.Fatal(len(seen))
	}
}
