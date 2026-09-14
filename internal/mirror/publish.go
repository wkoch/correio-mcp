package mirror

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/wkoch/correio-mcp/internal/mail"
	"log/slog"
	"time"
)

// Publish changes the observed folder, FTS and checkpoint in one transaction.
// Never deletes identities, annotations, content or operation history.
func (s *Store) Publish(ctx context.Context, run, folder string) (result error) {
	started := time.Now()
	phase := "staging"
	count := 0
	var ftsTime, participantTime time.Duration
	defer func() {
		slog.Info("mirror publication", "phase", phase, "messages", count, "duration_ms", time.Since(started).Milliseconds(), "fts_ms", ftsTime.Milliseconds(), "participants_ms", participantTime.Milliseconds(), "success", result == nil)
	}()

	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var account string
	var complete, verified, published bool
	var validity uint32
	if e = tx.QueryRowContext(ctx, "SELECT r.account,s.complete,s.verified,s.published,s.validity FROM scopes s JOIN runs r ON s.run=r.id WHERE s.run=? AND s.folder=?", run, folder).Scan(&account, &complete, &verified, &published, &validity); e != nil {
		return e
	}
	if published {
		return nil
	}
	if !complete || !verified {
		return ErrIncomplete
	}
	rows, e := tx.QueryContext(ctx, "SELECT key,summary FROM staging WHERE run=? AND folder=?", run, folder)
	if e != nil {
		return e
	}
	type entry struct{ k, raw string }
	var entries []entry
	for rows.Next() {
		var x entry
		if e = rows.Scan(&x.k, &x.raw); e != nil {
			rows.Close()
			return e
		}
		entries = append(entries, x)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	count = len(entries)
	phase = "occurrences"
	now := stamp()
	added, changed := 0, 0
	for _, x := range entries {
		var m mail.MessageSummary
		if json.Unmarshal([]byte(x.raw), &m) != nil {
			return ErrStorage
		}
		var local, previous string
		var present bool
		e = tx.QueryRowContext(ctx, "SELECT local_id,summary,present FROM occurrences WHERE key=?", x.k).Scan(&local, &previous, &present)
		kind := ""
		if e == sql.ErrNoRows {
			var candidates int
			if e = tx.QueryRowContext(ctx, `SELECT count(DISTINCT o.local_id),COALESCE(min(o.local_id),'') FROM mappings m JOIN occurrences o ON o.key=m.source WHERE m.target=? AND o.account=?`, x.k, account).Scan(&candidates, &local); e != nil {
				return e
			}
			if candidates != 1 {
				local = id()
			}
			added++
			kind = "appeared"
			if _, e = tx.ExecContext(ctx, "INSERT OR IGNORE INTO messages VALUES(?)", local); e != nil {
				return e
			}
		} else if e != nil {
			return e
		} else if previous != x.raw || !present {
			changed++
			kind = "changed"
		}
		if _, e = tx.ExecContext(ctx, `INSERT INTO occurrences VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(key) DO UPDATE SET summary=excluded.summary,subject=excluded.subject,message_id=excluded.message_id,date=excluded.date,internal_date=excluded.internal_date,present=1,observed_at=excluded.observed_at`, x.k, account, folder, validity, m.Reference.UID, local, x.raw, m.Subject, m.MessageID, m.Date.UTC().Format("2006-01-02T15:04:05Z"), m.InternalDate.UTC().Format("2006-01-02T15:04:05Z"), true, now); e != nil {
			return e
		}
		if kind != "" {
			if _, e = tx.ExecContext(ctx, "INSERT INTO changes VALUES(?,?,?,?,?,?)", run, x.k, kind, previous, x.raw, now); e != nil {
				return e
			}
		}
		if kind == "" {
			continue
		}
		participantStart := time.Now()
		if _, e = tx.ExecContext(ctx, "DELETE FROM participants WHERE occurrence=?", x.k); e != nil {
			return e
		}
		for role, addresses := range map[string][]string{"from": m.From, "to": m.To, "cc": m.Cc} {
			for _, address := range addresses {
				if _, e = tx.ExecContext(ctx, "INSERT OR IGNORE INTO participants VALUES(?,?,?)", x.k, role, address); e != nil {
					return e
				}
			}
		}
		participantTime += time.Since(participantStart)
		ftsStart := time.Now()
		if _, e = tx.ExecContext(ctx, "DELETE FROM search WHERE docid=(SELECT rowid FROM occurrences WHERE key=?)", x.k); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO search(docid,key,subject,body) VALUES((SELECT rowid FROM occurrences WHERE key=?),?,?,COALESCE((SELECT json_extract(data,'$.body') FROM content WHERE occurrence=?),''))", x.k, x.k, m.Subject, x.k); e != nil {
			return e
		}
		ftsTime += time.Since(ftsStart)
	}
	phase = "reconciliation"
	res, e := tx.ExecContext(ctx, `INSERT INTO changes SELECT ?,key,CASE WHEN validity<>? THEN 'uidvalidity_invalidated' ELSE 'absent_from_folder' END,summary,NULL,? FROM occurrences WHERE account=? AND folder=? AND present=1 AND key NOT IN (SELECT key FROM staging WHERE run=? AND folder=?)`, run, validity, now, account, folder, run, folder)
	if e != nil {
		return e
	}
	absent, e := res.RowsAffected()
	if e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, `UPDATE occurrences SET present=0,observed_at=? WHERE account=? AND folder=? AND present=1 AND key NOT IN (SELECT key FROM staging WHERE run=? AND folder=?)`, now, account, folder, run, folder); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, "INSERT INTO folders VALUES(?,?,?,?,?) ON CONFLICT(account,name) DO UPDATE SET validity=excluded.validity,last_sync=excluded.last_sync,checkpoint=excluded.checkpoint", account, folder, validity, now, run); e != nil {
		return e
	}
	phase = "relations"
	relationStart := time.Now()
	// Message-ID only yields candidate edges, including duplicate IDs. No identity merge.
	if _, e = tx.ExecContext(ctx, `INSERT OR IGNORE INTO relations SELECT a.local_id,b.local_id,'possible_same_message','inferred','equal Message-ID; identity unverified' FROM occurrences a JOIN occurrences b ON a.account=b.account AND a.message_id=b.message_id AND a.local_id<>b.local_id WHERE a.account=? AND a.folder=? AND a.message_id<>'' LIMIT 10000`, account, folder); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, `INSERT OR IGNORE INTO relations SELECT a.local_id,b.local_id,'reply','inferred','In-Reply-To/References header; duplicate IDs possible' FROM occurrences a CROSS JOIN json_each(json_extract(a.summary,'$.references')) ref CROSS JOIN occurrences b INDEXED BY occurrence_message ON b.account=a.account AND b.message_id=ref.value AND b.local_id<>a.local_id WHERE a.account=? AND (a.folder=? OR b.folder=?) LIMIT 10000`, account, folder, folder); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, `INSERT OR IGNORE INTO relations SELECT a.local_id,b.local_id,'reply','inferred','In-Reply-To header; duplicate IDs possible' FROM occurrences a CROSS JOIN json_each(json_extract(a.summary,'$.in_reply_to')) ref CROSS JOIN occurrences b INDEXED BY occurrence_message ON b.account=a.account AND b.message_id=ref.value AND b.local_id<>a.local_id WHERE a.account=? AND (a.folder=? OR b.folder=?) LIMIT 10000`, account, folder, folder); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, `INSERT OR IGNORE INTO relations SELECT a.local_id,b.local_id,'move','verified','COPYUID journal operation '||m.operation FROM mappings m JOIN occurrences a ON a.key=m.source JOIN occurrences b ON b.key=m.target WHERE a.account=?`, account); e != nil {
		return e
	}
	slog.Info("mirror publication relations", "duration_ms", time.Since(relationStart).Milliseconds(), "messages", count)
	phase = "commit"
	if _, e = tx.ExecContext(ctx, "UPDATE scopes SET published=1,added=?,changed=?,absent=?,cursor='' WHERE run=? AND folder=?", added, changed, absent, run, folder); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, "DELETE FROM staging WHERE run=? AND folder=?", run, folder); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, "UPDATE runs SET updated=?,error='',state=CASE WHEN NOT EXISTS(SELECT 1 FROM scopes WHERE run=? AND published=0) THEN 'complete' ELSE 'paused' END WHERE id=?", now, run, run); e != nil {
		return e
	}
	return tx.Commit()
}

func (s *Store) PutContent(ctx context.Context, m mail.MessageContent) error {
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	k := key(m.Reference)
	if _, e = tx.ExecContext(ctx, "INSERT INTO content VALUES(?,?,?,?,?) ON CONFLICT(occurrence) DO UPDATE SET data=excluded.data,body_hash=excluded.body_hash,origin=excluded.origin,observed_at=excluded.observed_at", k, encode(m), hash(m.Body), "IMAP BODY.PEEK selected MIME text part", stamp()); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, "DELETE FROM body_failures WHERE occurrence=?", k); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, "UPDATE search SET body=? WHERE docid=(SELECT rowid FROM occurrences WHERE key=?)", m.Body, k); e != nil {
		return e
	}
	return tx.Commit()
}
func (s *Store) Annotate(ctx context.Context, account, local, name, value string) error {
	if len(name) == 0 || len(name) > 100 || len(value) > 4096 {
		return ErrInput
	}
	var count int
	if e := s.db.QueryRowContext(ctx, "SELECT count(*) FROM annotations WHERE local_id=? AND name<>?", local, name).Scan(&count); e != nil {
		return e
	}
	if count >= 100 {
		return ErrInput
	}
	res, e := s.db.ExecContext(ctx, "INSERT INTO annotations SELECT ?,?,? WHERE EXISTS(SELECT 1 FROM occurrences WHERE account=? AND local_id=?) ON CONFLICT(local_id,name) DO UPDATE SET value=excluded.value", local, name, value, account, local)
	if e != nil {
		return e
	}
	n, e := res.RowsAffected()
	if n == 0 {
		return ErrInput
	}
	return e
}

// RecordMove records verified COPYUID evidence separately from observed location.
// New destinations can reuse an unambiguous source ID. Previously observed
// destinations keep their own ID and a verified edge; annotations are never merged.
func (s *Store) RecordMove(ctx context.Context, source, dest mail.Reference, operation string) error {
	if source.Validate() != nil || dest.Validate() != nil || source.AccountID != dest.AccountID || operation == "" {
		return ErrInput
	}
	_, e := s.db.ExecContext(ctx, "INSERT OR IGNORE INTO mappings VALUES(?,?,?)", key(source), key(dest), operation)
	return e
}
