package mirror

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/wkoch/correio-mcp/internal/mail"
)

const bodySchema = `
CREATE TABLE body_failures(
 occurrence TEXT PRIMARY KEY REFERENCES occurrences(key),
 code TEXT NOT NULL,
 retryable INTEGER NOT NULL,
 attempts INTEGER NOT NULL,
 updated TEXT NOT NULL
);
PRAGMA user_version=2;
`

type BodyFailure struct {
	Reference mail.Reference `json:"reference"`
	Phase     string         `json:"phase"`
	Code      string         `json:"error_code"`
	Retryable bool           `json:"retryable"`
	Attempts  int            `json:"attempts"`
	Updated   string         `json:"updated_at"`
}

func (s *Store) recordBodyFailure(ctx context.Context, ref mail.Reference, err error, attempts int) error {
	code, retryable := "read_failed", false
	var failure *mail.ReadFailure
	if errors.As(err, &failure) {
		code, retryable = failure.Code, failure.Retryable
	}
	if errors.Is(err, context.DeadlineExceeded) {
		code, retryable = "timeout", true
	}
	if errors.Is(err, context.Canceled) {
		code, retryable = "canceled", true
		attempts--
	}
	_, e := s.db.ExecContext(ctx, `INSERT INTO body_failures VALUES(?,?,?,?,?) ON CONFLICT(occurrence) DO UPDATE SET code=excluded.code,retryable=excluded.retryable,attempts=excluded.attempts,updated=excluded.updated`, key(ref), code, retryable, attempts, stamp())
	return e
}

const bodyScope = ` FROM occurrences o JOIN scopes f ON f.folder=o.folder AND f.run=? AND f.published=1 LEFT JOIN content c ON c.occurrence=o.key LEFT JOIN body_failures b ON b.occurrence=o.key WHERE o.account=? AND o.present=1`

func (s *Store) bodyDetails(ctx context.Context, r *Run) error {
	e := s.db.QueryRowContext(ctx, `SELECT
 COALESCE(SUM(c.occurrence IS NOT NULL),0),
 COALESCE(SUM(c.occurrence IS NULL AND (b.occurrence IS NULL OR (b.retryable=1 AND b.attempts<3))),0),
 COALESCE(SUM(c.occurrence IS NULL AND b.occurrence IS NOT NULL AND (b.retryable=0 OR b.attempts>=3)),0)`+bodyScope, r.ID, r.Account).Scan(&r.ImportedBodies, &r.PendingBodies, &r.FailedBodies)
	if e != nil {
		return e
	}
	rows, e := s.db.QueryContext(ctx, `SELECT o.key,b.code,b.retryable,b.attempts,b.updated`+bodyScope+` AND c.occurrence IS NULL AND b.occurrence IS NOT NULL ORDER BY o.key LIMIT 201`, r.ID, r.Account)
	if e != nil {
		return e
	}
	defer rows.Close()
	r.BodyFailures = []BodyFailure{}
	for rows.Next() {
		var b BodyFailure
		var raw string
		b.Phase = "body_import"
		if e = rows.Scan(&raw, &b.Code, &b.Retryable, &b.Attempts, &b.Updated); e != nil {
			return e
		}
		if e = json.Unmarshal([]byte(raw), &b.Reference); e != nil {
			return e
		}
		r.BodyFailures = append(r.BodyFailures, b)
	}
	if len(r.BodyFailures) > 200 {
		r.BodyFailures = r.BodyFailures[:200]
		r.BodyFailuresTruncated = true
	}
	return rows.Err()
}
