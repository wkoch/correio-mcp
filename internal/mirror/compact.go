package mirror

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/wkoch/correio-mcp/internal/mail"
)

const compactItemBudget = 16 * 1024

type CompactHit struct {
	LocalID          string         `json:"local_id"`
	Reference        mail.Reference `json:"reference"`
	Subject          string         `json:"subject"`
	From             []string       `json:"from"`
	InternalDate     time.Time      `json:"internal_date"`
	Snippet          string         `json:"snippet,omitempty"`
	PreviewTruncated bool           `json:"preview_truncated"`
	BodyState        string         `json:"body_state"`
	Truncated        bool           `json:"truncated"`
	Present          bool           `json:"present"`
	LastSync         string         `json:"last_valid_sync"`
}

func clipPreview(s string, n int) (string, bool) {
	r := []rune(s)
	if len(r) <= n {
		return s, false
	}
	return string(r[:n-1]) + "…", true
}

func (s *Store) searchCompact(ctx context.Context, q Query) (Page, error) {
	if q.Limit == 0 {
		q.Limit = 10
	}
	out := Page{Messages: []Hit{}, CompactMessages: []CompactHit{}, Compact: true, Untrusted: true, Limit: q.Limit, DateBasis: "INTERNALDATE UTC; since inclusive, before exclusive"}
	where, args, err := queryFilter(q)
	if err != nil {
		return out, err
	}
	joins := occurrenceJoins
	excerpt := "''"
	if q.Text != "" {
		// FTS4 snippet must run on the MATCH cursor, not a materialized CTE.
		joins += " JOIN search ON search.docid=o.rowid "
		excerpt = "snippet(search, '', '', ' … ', -1, 24)"
	}
	args = append(args, q.Limit+1, q.Offset)
	rows, err := s.db.QueryContext(ctx, `SELECT o.local_id,o.summary,o.present,f.last_sync,COALESCE(json_extract(c.data,'$.truncated'),0),`+stateSQL+`,`+excerpt+joins+` WHERE `+where+` ORDER BY o.internal_date DESC,o.key LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	used := 2 // JSON array brackets; the item budget excludes the fixed page envelope.
	for rows.Next() {
		if len(out.CompactMessages) == q.Limit {
			out.NextOffset = q.Offset + len(out.CompactMessages)
			break
		}
		var h CompactHit
		var raw string
		if err = rows.Scan(&h.LocalID, &raw, &h.Present, &h.LastSync, &h.Truncated, &h.BodyState, &h.Snippet); err != nil {
			return out, err
		}
		var summary mail.MessageSummary
		if json.Unmarshal([]byte(raw), &summary) != nil {
			return out, ErrStorage
		}
		h.Reference = summary.Reference
		h.InternalDate = summary.InternalDate
		h.Subject, h.PreviewTruncated = clipPreview(summary.Subject, 160)
		h.From = []string{}
		for _, address := range summary.From[:min(3, len(summary.From))] {
			clipped, cut := clipPreview(address, 320)
			h.From = append(h.From, clipped)
			h.PreviewTruncated = h.PreviewTruncated || cut
		}
		h.PreviewTruncated = h.PreviewTruncated || len(summary.From) > 3
		var cut bool
		h.Snippet, cut = clipPreview(h.Snippet, 320)
		h.PreviewTruncated = h.PreviewTruncated || cut || strings.Contains(h.Snippet, " … ")
		encoded, e := json.Marshal(h)
		if e != nil {
			return out, ErrStorage
		}
		cost := len(encoded)
		if len(out.CompactMessages) > 0 {
			cost++
		}
		if used+cost > compactItemBudget {
			if len(out.CompactMessages) == 0 {
				return out, ErrInput
			}
			out.NextOffset = q.Offset + len(out.CompactMessages)
			break
		}
		used += cost
		out.CompactMessages = append(out.CompactMessages, h)
	}
	return out, rows.Err()
}
