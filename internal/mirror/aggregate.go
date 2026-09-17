package mirror

import "context"

type AggregateQuery struct {
	Query
	GroupBy string `json:"group_by,omitempty" jsonschema:"Optional grouping: folder, sender, day or month. Empty returns totals only."`
}
type CountGroup struct {
	Value string `json:"value"`
	Count int64  `json:"count"`
}
type AggregatePage struct {
	Total          int64        `json:"total"`
	ImportedBodies int64        `json:"imported_bodies"`
	PendingBodies  int64        `json:"pending_bodies"`
	FailedBodies   int64        `json:"failed_bodies"`
	Groups         []CountGroup `json:"groups"`
	GroupBy        string       `json:"group_by"`
	NextOffset     int          `json:"next_offset"`
	Limit          int          `json:"limit"`
	DateBasis      string       `json:"date_basis"`
	CountBasis     string       `json:"count_basis"`
	Untrusted      bool         `json:"untrusted"`
}

const occurrenceJoins = ` FROM occurrences o JOIN folders f ON f.account=o.account AND f.name=o.folder LEFT JOIN content c ON c.occurrence=o.key LEFT JOIN body_failures b ON b.occurrence=o.key `

// Aggregate counts published local occurrences, not inferred message identities.
// Totals and the group page share one read transaction.
func (s *Store) Aggregate(ctx context.Context, q AggregateQuery) (AggregatePage, error) {
	if q.Compact {
		return AggregatePage{}, ErrInput
	}
	if q.Limit == 0 {
		q.Limit = 50
	}
	out := AggregatePage{Groups: []CountGroup{}, GroupBy: q.GroupBy, Limit: q.Limit, DateBasis: "INTERNALDATE UTC; since inclusive, before exclusive", CountBasis: "local occurrences; sender groups may overlap; text covers indexed subjects and imported body portions only", Untrusted: true}
	where, args, err := queryFilter(q.Query)
	if err != nil {
		return out, err
	}
	group, join := "", ""
	switch q.GroupBy {
	case "":
	case "folder":
		group = "o.folder"
	case "day":
		group = "substr(o.internal_date,1,10)"
	case "month":
		group = "substr(o.internal_date,1,7)"
	case "sender":
		group = "COALESCE(lower(p.address),'')"
		join = " LEFT JOIN participants p ON p.occurrence=o.key AND p.role='from' "
	default:
		return out, ErrInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, `SELECT count(*),COALESCE(sum(c.occurrence IS NOT NULL),0),COALESCE(sum((`+stateSQL+`)='pending'),0),COALESCE(sum((`+stateSQL+`)='failed'),0)`+occurrenceJoins+` WHERE `+where, args...).Scan(&out.Total, &out.ImportedBodies, &out.PendingBodies, &out.FailedBodies)
	if err != nil {
		return out, err
	}
	if group != "" {
		pageArgs := append(append([]any{}, args...), q.Limit+1, q.Offset)
		rows, e := tx.QueryContext(ctx, `SELECT `+group+` AS value,count(DISTINCT o.key) AS n`+occurrenceJoins+join+` WHERE `+where+` GROUP BY value ORDER BY n DESC,value LIMIT ? OFFSET ?`, pageArgs...)
		if e != nil {
			return out, e
		}
		for rows.Next() {
			var g CountGroup
			if e = rows.Scan(&g.Value, &g.Count); e != nil {
				rows.Close()
				return out, e
			}
			out.Groups = append(out.Groups, g)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return out, e
		}
		if len(out.Groups) > q.Limit {
			out.Groups = out.Groups[:q.Limit]
			out.NextOffset = q.Offset + q.Limit
		}
	}
	return out, tx.Commit()
}
