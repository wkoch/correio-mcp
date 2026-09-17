package mirror

import (
	"context"
	"encoding/json"
	"github.com/wkoch/correio-mcp/internal/mail"
	"strings"
	"time"
)

type Query struct {
	Compact       bool   `json:"compact,omitempty" jsonschema:"Return compact_messages with bounded previews instead of full metadata; expand via get_local_message."`
	BodyState     string `json:"body_state,omitempty"`
	AccountID     string `json:"account_id"`
	Text          string `json:"text,omitempty"`
	Folder        string `json:"folder,omitempty"`
	From          string `json:"from,omitempty"`
	Recipient     string `json:"recipient,omitempty"`
	Since         string `json:"since,omitempty"`
	Before        string `json:"before,omitempty"`
	Flag          string `json:"flag,omitempty"`
	Limit         int    `json:"limit,omitempty"`
	Offset        int    `json:"offset,omitempty"`
	IncludeAbsent bool   `json:"include_absent,omitempty"`
}
type Hit struct {
	BodyState     string `json:"body_state"`
	BodyErrorCode string `json:"body_error_code,omitempty"`
	BodyAttempts  int    `json:"body_attempts"`
	LocalID       string `json:"local_id"`
	mail.MessageSummary
	Present    bool   `json:"present"`
	ObservedAt string `json:"observed_at"`
	LastSync   string `json:"last_valid_sync"`
	HasBody    bool   `json:"has_body"`
	Truncated  bool   `json:"truncated"`
	BodyLimit  int    `json:"body_limit"`
	Untrusted  bool   `json:"untrusted"`
}
type Page struct {
	CompactMessages []CompactHit `json:"compact_messages,omitempty"`
	Compact         bool         `json:"compact,omitempty"`
	Untrusted       bool         `json:"untrusted,omitempty"`
	Messages        []Hit        `json:"messages"`
	NextOffset      int          `json:"next_offset"`
	Limit           int          `json:"limit"`
	DateBasis       string       `json:"date_basis"`
}

func (s *Store) Search(ctx context.Context, q Query) (Page, error) {
	if q.Compact {
		return s.searchCompact(ctx, q)
	}
	out := Page{Messages: []Hit{}, DateBasis: "INTERNALDATE UTC; since inclusive, before exclusive"}
	if q.Limit == 0 {
		q.Limit = 50
	}
	out.Limit = q.Limit
	where, args, err := queryFilter(q)
	if err != nil {
		return out, err
	}
	args = append(args, q.Limit+1, q.Offset)
	rows, e := s.db.QueryContext(ctx, `SELECT o.local_id,o.summary,o.present,o.observed_at,f.last_sync,c.occurrence IS NOT NULL,COALESCE(json_extract(c.data,'$.truncated'),0),COALESCE(json_extract(c.data,'$.body_limit'),0),`+stateSQL+`,COALESCE(b.code,''),COALESCE(b.attempts,0) FROM occurrences o JOIN folders f ON f.account=o.account AND f.name=o.folder LEFT JOIN content c ON c.occurrence=o.key LEFT JOIN body_failures b ON b.occurrence=o.key WHERE `+where+` ORDER BY o.internal_date DESC,o.key LIMIT ? OFFSET ?`, args...)
	if e != nil {
		return out, e
	}
	defer rows.Close()
	for rows.Next() {
		var h Hit
		var raw string
		h.Untrusted = true
		if e = rows.Scan(&h.LocalID, &raw, &h.Present, &h.ObservedAt, &h.LastSync, &h.HasBody, &h.Truncated, &h.BodyLimit, &h.BodyState, &h.BodyErrorCode, &h.BodyAttempts); e != nil {
			return out, e
		}
		if json.Unmarshal([]byte(raw), &h.MessageSummary) != nil {
			return out, ErrStorage
		}
		out.Messages = append(out.Messages, h)
	}
	if len(out.Messages) > q.Limit {
		out.Messages = out.Messages[:q.Limit]
		out.NextOffset = q.Offset + q.Limit
	}
	return out, rows.Err()
}

type Relation struct {
	Source    string `json:"source"`
	Target    string `json:"target"`
	Kind      string `json:"kind"`
	Certainty string `json:"certainty"`
	Evidence  string `json:"evidence"`
}
type ContentObservation struct {
	mail.MessageContent
	Hash       string `json:"body_hash"`
	Origin     string `json:"origin"`
	ObservedAt string `json:"observed_at"`
}
type LocalMessage struct {
	LocalID     string               `json:"local_id"`
	Contents    []ContentObservation `json:"contents"`
	Annotations map[string]string    `json:"annotations"`
	Relations   []Relation           `json:"relations"`
	Untrusted   bool                 `json:"untrusted"`
}

func (s *Store) Get(ctx context.Context, account, local string) (LocalMessage, error) {
	out := LocalMessage{LocalID: local, Contents: []ContentObservation{}, Annotations: map[string]string{}, Relations: []Relation{}, Untrusted: true}
	var n int
	if e := s.db.QueryRowContext(ctx, "SELECT count(*) FROM occurrences WHERE account=? AND local_id=?", account, local).Scan(&n); e != nil {
		return out, e
	}
	if n == 0 {
		return out, ErrInput
	}
	rows, e := s.db.QueryContext(ctx, "SELECT c.data,c.body_hash,c.origin,c.observed_at FROM content c JOIN occurrences o ON o.key=c.occurrence WHERE o.account=? AND o.local_id=? LIMIT 10", account, local)
	if e != nil {
		return out, e
	}
	for rows.Next() {
		var raw string
		var m ContentObservation
		if e = rows.Scan(&raw, &m.Hash, &m.Origin, &m.ObservedAt); e != nil {
			break
		}
		e = json.Unmarshal([]byte(raw), &m.MessageContent)
		if e != nil {
			break
		}
		out.Contents = append(out.Contents, m)
	}
	if e == nil {
		e = rows.Err()
	}
	rows.Close()
	if e != nil {
		return out, e
	}
	rows, e = s.db.QueryContext(ctx, "SELECT name,value FROM annotations WHERE local_id=?", local)
	if e != nil {
		return out, e
	}
	for rows.Next() {
		var k, v string
		if e = rows.Scan(&k, &v); e != nil {
			break
		}
		out.Annotations[k] = v
	}
	if e == nil {
		e = rows.Err()
	}
	rows.Close()
	if e != nil {
		return out, e
	}
	rows, e = s.db.QueryContext(ctx, "SELECT source,target,kind,certainty,evidence FROM relations WHERE source=? OR target=? LIMIT 200", local, local)
	if e != nil {
		return out, e
	}
	defer rows.Close()
	for rows.Next() {
		var r Relation
		if e = rows.Scan(&r.Source, &r.Target, &r.Kind, &r.Certainty, &r.Evidence); e != nil {
			return out, e
		}
		out.Relations = append(out.Relations, r)
	}
	return out, rows.Err()
}
func (s *Store) Abandon(ctx context.Context, account, run string) error {
	_, e := s.db.ExecContext(ctx, "UPDATE runs SET state='abandoned',updated=? WHERE account=? AND id=? AND state='paused'", stamp(), account, run)
	return e
}

const stateSQL = "CASE WHEN c.occurrence IS NOT NULL THEN 'imported' WHEN b.occurrence IS NOT NULL AND (b.retryable=0 OR b.attempts>=3) THEN 'failed' ELSE 'pending' END"

func queryFilter(q Query) (string, []any, error) {
	if mail.ValidateAccountID(q.AccountID) != nil || q.Limit < 1 || q.Limit > 200 || q.Offset < 0 || q.Offset > 100000 || len(q.Text) > 1000 || len(q.From) > 320 || len(q.Recipient) > 320 || len(q.Flag) > 100 {
		return "", nil, ErrInput
	}
	if q.BodyState != "" && q.BodyState != "pending" && q.BodyState != "imported" && q.BodyState != "failed" {
		return "", nil, ErrInput
	}
	where := "o.account=?"
	args := []any{q.AccountID}
	if q.BodyState != "" {
		where += " AND (" + stateSQL + ")=?"
		args = append(args, q.BodyState)
	}
	if !q.IncludeAbsent {
		where += " AND o.present=1"
	}
	if q.Text != "" {
		tokens := strings.Fields(q.Text)
		for i, t := range tokens {
			tokens[i] = "\"" + strings.ReplaceAll(t, "\"", "\"\"") + "\""
		}
		if q.Compact {
			where += " AND search MATCH ?"
		} else {
			where += " AND o.key IN (SELECT key FROM search WHERE search MATCH ?)"
		}
		args = append(args, strings.Join(tokens, " AND "))
	}
	if q.Folder != "" {
		where += " AND o.folder=?"
		args = append(args, q.Folder)
	}
	for _, f := range []struct{ v, role string }{{q.From, "p.role='from'"}, {q.Recipient, "p.role IN ('to','cc')"}} {
		if f.v != "" {
			where += " AND EXISTS(SELECT 1 FROM participants p WHERE p.occurrence=o.key AND " + f.role + " AND p.address=? COLLATE NOCASE)"
			args = append(args, f.v)
		}
	}
	for _, d := range []struct{ v, op string }{{q.Since, ">="}, {q.Before, "<"}} {
		if d.v != "" {
			t, e := time.Parse("2006-01-02", d.v)
			if e != nil {
				return "", nil, ErrInput
			}
			where += " AND o.internal_date " + d.op + " ?"
			args = append(args, t.Format("2006-01-02T15:04:05Z"))
		}
	}
	if q.Flag != "" {
		where += " AND EXISTS(SELECT 1 FROM json_each(json_extract(o.summary,'$.flags')) WHERE value=?)"
		args = append(args, q.Flag)
	}
	return where, args, nil
}
