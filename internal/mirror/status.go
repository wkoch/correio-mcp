package mirror

import (
	"context"
	"encoding/json"
	"github.com/wkoch/correio-mcp/internal/mail"
)

type Difference struct {
	Reference  mail.Reference `json:"reference"`
	Kind       string         `json:"kind"`
	ObservedAt string         `json:"observed_at"`
}

func (s *Store) details(ctx context.Context, r *Run) error {
	r.Differences = []Difference{}
	r.Ambiguities = []Relation{}
	for i := range r.Scopes {
		f := &r.Scopes[i]
		if e := s.db.QueryRowContext(ctx, "SELECT COALESCE((SELECT last_sync FROM folders WHERE account=? AND name=?),'')", r.Account, f.Folder).Scan(&f.LastSync); e != nil {
			return e
		}
	}
	if e := s.db.QueryRowContext(ctx, `SELECT count(*) FROM occurrences o JOIN scopes f ON f.folder=o.folder AND f.run=? AND f.published=1 LEFT JOIN content c ON c.occurrence=o.key WHERE o.account=? AND o.present=1 AND c.occurrence IS NULL`, r.ID, r.Account).Scan(&r.PendingBodies); e != nil {
		return e
	}
	rows, e := s.db.QueryContext(ctx, "SELECT occurrence,kind,observed_at FROM changes WHERE run=? ORDER BY rowid LIMIT 201", r.ID)
	if e != nil {
		return e
	}
	for rows.Next() {
		var d Difference
		var raw string
		if e = rows.Scan(&raw, &d.Kind, &d.ObservedAt); e != nil {
			break
		}
		if e = json.Unmarshal([]byte(raw), &d.Reference); e != nil {
			break
		}
		r.Differences = append(r.Differences, d)
	}
	if e == nil {
		e = rows.Err()
	}
	rows.Close()
	if e != nil {
		return e
	}
	if len(r.Differences) > 200 {
		r.Differences = r.Differences[:200]
		r.DifferencesTruncated = true
	}
	rows, e = s.db.QueryContext(ctx, `SELECT DISTINCT rel.source,rel.target,rel.kind,rel.certainty,rel.evidence FROM relations rel JOIN occurrences o ON o.local_id=rel.source JOIN scopes f ON f.folder=o.folder AND f.run=? AND f.published=1 WHERE o.account=? AND rel.certainty='inferred' LIMIT 201`, r.ID, r.Account)
	if e != nil {
		return e
	}
	defer rows.Close()
	for rows.Next() {
		var rel Relation
		if e = rows.Scan(&rel.Source, &rel.Target, &rel.Kind, &rel.Certainty, &rel.Evidence); e != nil {
			return e
		}
		r.Ambiguities = append(r.Ambiguities, rel)
	}
	if len(r.Ambiguities) > 200 {
		r.Ambiguities = r.Ambiguities[:200]
		r.AmbiguitiesTruncated = true
	}
	return rows.Err()
}
