package mirror

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/mail"
	"golang.org/x/sys/unix"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

// InventoryPage is bounded, resumable and includes validity even for empty folders.
// Complete means the fixed UID horizon was exhausted, not a server snapshot.
type InventoryPage struct {
	Messages []mail.MessageSummary
	Cursor   string
	Validity uint32
	Complete bool
}
type Source interface {
	ListFolders(context.Context, config.Account, string, int) (mail.FolderPage, error)
	Inventory(context.Context, config.Account, string, string, int) (InventoryPage, error)
	GetMessage(context.Context, config.Account, mail.Reference, int) (mail.MessageContent, error)
}
type SyncRequest struct {
	RetryBodyFailures bool     `json:"retry_body_failures,omitempty"`
	AccountID         string   `json:"account_id"`
	RunID             string   `json:"run_id,omitempty"`
	Folders           []string `json:"folders,omitempty"`
	Mode              string   `json:"mode,omitempty"`
	BodyPolicy        string   `json:"body_policy,omitempty"`
	BodyLimit         int      `json:"body_limit,omitempty"`
	PageSize          int      `json:"page_size,omitempty"`
	MaxPages          int      `json:"max_pages,omitempty"`
	MaxBodies         int      `json:"max_bodies,omitempty"`
	Abandon           bool     `json:"abandon,omitempty"`
}

// Advance performs a bounded batch. The CLI holds its durable process lock across
// this call; SQLite transactions are only open for staging or publication, never I/O.
func (s *Store) Advance(ctx context.Context, src Source, a config.Account, q SyncRequest) (Run, error) {
	if q.AccountID != a.ID {
		return Run{}, ErrInput
	}
	if mail.ValidateAccountID(a.ID) != nil {
		return Run{}, ErrInput
	}
	fd, err := unix.Open(filepath.Join(s.dir, "mirror-"+hash(a.ID)+".lock"), unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return Run{}, ErrStorage
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&0777 != 0600 || int(st.Uid) != os.Getuid() || st.Nlink != 1 {
		return Run{}, ErrStorage
	}
	if unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB) != nil {
		return Run{}, ErrBusy
	}
	defer unix.Flock(fd, unix.LOCK_UN)
	if e := s.BindAccount(ctx, a); e != nil {
		return Run{}, e
	}

	if q.PageSize == 0 {
		q.PageSize = 50
	}
	if q.MaxPages == 0 {
		q.MaxPages = 4
	}
	if q.BodyLimit == 0 {
		q.BodyLimit = 65536
	}
	if q.BodyPolicy == "" {
		q.BodyPolicy = "none"
	}
	if q.PageSize < 1 || q.PageSize > 200 || q.MaxPages < 1 || q.MaxPages > 20 || q.MaxBodies < 0 || q.MaxBodies > 100 || q.BodyLimit < 1 || q.BodyLimit > 65536 || (q.BodyPolicy != "none" && q.BodyPolicy != "missing") || (q.Mode != "" && q.Mode != "initial" && q.Mode != "incremental" && q.Mode != "full") {
		return Run{}, ErrInput
	}
	if q.Abandon {
		if q.RunID == "" {
			return Run{}, ErrInput
		}
		if e := s.Abandon(ctx, a.ID, q.RunID); e != nil {
			return Run{}, e
		}
		return s.Status(ctx, a.ID, q.RunID)
	}
	var r Run
	var e error
	if evidence, ok := src.(interface {
		ConfirmedMoves(string) ([]mail.MovesResult, error)
	}); ok {
		moves, err := evidence.ConfirmedMoves(a.ID)
		if err != nil {
			return r, err
		}
		for _, op := range moves {
			for _, item := range op.Items {
				if item.Status == "succeeded" && item.Destination != nil {
					if err = s.RecordMove(ctx, item.Reference, *item.Destination, op.OperationID); err != nil {
						return r, err
					}
				}
			}
		}
	}

	if q.RunID == "" {
		folders := q.Folders
		if len(folders) == 0 {
			cursor := ""
			for pages := 0; ; pages++ {
				if pages >= 100 {
					return r, ErrIncomplete
				}
				p, err := src.ListFolders(ctx, a, cursor, 200)
				if err != nil {
					return r, err
				}
				for _, f := range p.Folders {
					if f.Selectable {
						folders = append(folders, f.Name)
					}
				}
				if len(folders) > 1000 {
					return r, ErrInput
				}
				if p.NextCursor == "" {
					break
				}
				if p.NextCursor == cursor {
					return r, ErrIncomplete
				}
				cursor = p.NextCursor
			}
		}
		if len(q.Folders) == 0 {
			rows, err := s.db.QueryContext(ctx, "SELECT name FROM folders WHERE account=?", a.ID)
			if err != nil {
				return r, err
			}
			seen := map[string]bool{}
			for _, f := range folders {
				seen[f] = true
			}
			for rows.Next() {
				var f string
				if err = rows.Scan(&f); err != nil {
					rows.Close()
					return r, err
				}
				if !seen[f] {
					folders = append(folders, f)
				}
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return r, err
			}
		}
		r, e = s.Start(ctx, a.ID, folders, q.BodyPolicy, q.BodyLimit)
	} else {
		r, e = s.Status(ctx, a.ID, q.RunID)
	}
	if e != nil {
		return r, e
	}
	phase := "collection"
	phaseStart := time.Now()
	reportPhase := func() {
		slog.Info("mirror sync phase", "phase", phase, "duration_ms", time.Since(phaseStart).Milliseconds())
	}
	setPhase := func(next string) { reportPhase(); phase = next; phaseStart = time.Now() }
	defer func() { reportPhase() }()
	fail := func(err error) (Run, error) {
		code := phase + "_failed"
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			code = phase + "_interrupted"
			if errors.Is(err, context.DeadlineExceeded) {
				code = phase + "_timeout"
			}
		}
		if errors.Is(err, ErrIncomplete) {
			code = "scope_changed_restart_required"
		}
		// Preserve only a category and technical mismatch metadata, never values.
		var diagnostic *VerificationDiagnostic
		if errors.As(err, &diagnostic) {
			code = encode(struct {
				Code       string                  `json:"code"`
				Diagnostic *VerificationDiagnostic `json:"diagnostic"`
			}{code, diagnostic})
		}
		_, saveErr := s.db.Exec("UPDATE runs SET error=?,updated=? WHERE id=?", code, stamp(), r.ID)
		if saveErr != nil {
			return r, saveErr
		}
		return s.Status(context.WithoutCancel(ctx), a.ID, r.ID)
	}
	if r.State != "paused" {
		if r.State == "complete" && r.Policy == "missing" && q.MaxBodies > 0 {
			setPhase("body_import")
			if e = s.importBodies(ctx, src, a, r, q.MaxBodies, q.RetryBodyFailures); e != nil {
				return fail(e)
			}
			if _, e = s.db.ExecContext(ctx, "UPDATE runs SET error='',updated=? WHERE id=?", stamp(), r.ID); e != nil {
				return r, e
			}
		}
		return s.Status(context.WithoutCancel(ctx), a.ID, r.ID)
	}
	if _, e = s.db.ExecContext(ctx, "UPDATE runs SET error='' WHERE id=?", r.ID); e != nil {
		return r, e
	}
	batchStart := time.Now()
	pages := 0
	for _, f := range r.Scopes {
		if f.Published {
			continue
		}
		setPhase("collection")
		cursor := f.Cursor
		for !f.Complete && pages < q.MaxPages {
			if err := ctx.Err(); err != nil {
				return fail(err)
			}
			p, err := src.Inventory(ctx, a, f.Folder, cursor, q.PageSize)
			pages++
			if err != nil {
				return fail(err)
			}
			if (!p.Complete && (p.Cursor == "" || p.Cursor == cursor)) || len(p.Messages) > q.PageSize {
				return fail(ErrIncomplete)
			}
			if err = s.Stage(ctx, r.ID, f.Folder, p.Messages, p.Cursor, p.Validity, p.Complete); err != nil {
				return fail(err)
			}
			cursor = p.Cursor
			f.Complete = p.Complete
			f.Validity = p.Validity
		}
		if !f.Complete {
			break
		}
		// Verification is itself paginated/resumable. Prefix 'verify:' persists phase.
		verifyCursor := ""
		if len(cursor) >= 7 && cursor[:7] == "verify:" {
			verifyCursor = cursor[7:]
		}
		if !f.Verified && (len(cursor) < 7 || cursor[:7] != "verify:") {
			if _, e = s.db.ExecContext(ctx, "UPDATE scopes SET cursor='verify:' WHERE run=? AND folder=?", r.ID, f.Folder); e != nil {
				return r, e
			}
		}
		verified := f.Verified
		setPhase("verification")
		for !verified && pages < q.MaxPages {
			p, err := src.Inventory(ctx, a, f.Folder, verifyCursor, q.PageSize)
			pages++
			if err != nil {
				return fail(err)
			}
			if p.Validity != f.Validity || (!p.Complete && (p.Cursor == "" || p.Cursor == verifyCursor)) {
				return fail(ErrIncomplete)
			}
			for _, m := range p.Messages {
				var raw string
				if err = s.db.QueryRowContext(ctx, "SELECT summary FROM staging WHERE run=? AND folder=? AND key=?", r.ID, f.Folder, key(m.Reference)).Scan(&raw); err != nil {
					if errors.Is(err, sql.ErrNoRows) {
						return fail(&VerificationDiagnostic{Field: "reference", Reference: m.Reference})
					}
					return fail(err)
				}
				if field := storedSummaryDifference(raw, m); field != "" {
					return fail(&VerificationDiagnostic{Field: field, Reference: m.Reference})
				}
			}
			// The adapter encodes observed count; additionally compare full scope count
			// at the end via a persisted verification key set, avoiding missed removals.
			if err = s.verifyPage(ctx, r.ID, f.Folder, p); err != nil {
				return fail(err)
			}
			verifyCursor = p.Cursor
			if p.Complete {
				verified = true
				break
			}
		}
		if !verified {
			break
		}
		// A verified scope is a historical observation, not a live snapshot.
		// Reuse it on retry; a new run is required to observe subsequent changes.
		if !f.Verified && (pages >= q.MaxPages || time.Since(batchStart) >= time.Second) {
			break
		}
		setPhase("publication")
		if e = s.Publish(ctx, r.ID, f.Folder); e != nil {
			return fail(e)
		}
	}
	r, e = s.Status(ctx, a.ID, r.ID)
	if e != nil {
		return r, e
	}
	// Content is progressive, immutable-by-reference and separately atomic. An
	// inventory failure never overwrites an existing body or a valid folder scope.
	if r.Policy == "missing" && q.MaxBodies > 0 {
		setPhase("body_import")
		if e = s.importBodies(ctx, src, a, r, q.MaxBodies, q.RetryBodyFailures); e != nil {
			return fail(e)
		}
	}
	return s.Status(context.WithoutCancel(ctx), a.ID, r.ID)
}
func (s *Store) verifyPage(ctx context.Context, run, folder string, p InventoryPage) error {
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	for _, m := range p.Messages {
		if _, e = tx.ExecContext(ctx, "INSERT OR IGNORE INTO verification VALUES(?,?,?)", run, folder, key(m.Reference)); e != nil {
			return e
		}
	}
	if p.Complete {
		var missing int
		if e = tx.QueryRowContext(ctx, "SELECT count(*) FROM staging WHERE run=? AND folder=? AND key NOT IN(SELECT key FROM verification WHERE run=? AND folder=?)", run, folder, run, folder).Scan(&missing); e != nil {
			return e
		}
		if missing != 0 {
			return ErrIncomplete
		}
	}
	if _, e = tx.ExecContext(ctx, "UPDATE scopes SET cursor=?,verified=? WHERE run=? AND folder=?", verificationCheckpoint(p), p.Complete, run, folder); e != nil {
		return e
	}
	return tx.Commit()
}
func (s *Store) importBodies(ctx context.Context, src Source, a config.Account, r Run, limit int, retry bool) error {
	rows, e := s.db.QueryContext(ctx, `SELECT o.summary,COALESCE(b.attempts,0) FROM occurrences o JOIN scopes f ON f.folder=o.folder AND f.run=? AND f.published=1 LEFT JOIN content c ON c.occurrence=o.key LEFT JOIN body_failures b ON b.occurrence=o.key WHERE o.account=? AND o.present=1 AND c.occurrence IS NULL AND (b.occurrence IS NULL OR (b.retryable=1 AND b.attempts<3) OR ?) ORDER BY COALESCE(b.attempts,0),o.key LIMIT ?`, r.ID, a.ID, retry, limit)
	if e != nil {
		return e
	}
	var messages []mail.MessageSummary
	var attempts []int
	for rows.Next() {
		var raw string
		var m mail.MessageSummary
		var attempt int
		if e = rows.Scan(&raw, &attempt); e != nil {
			break
		}
		if e = json.Unmarshal([]byte(raw), &m); e != nil {
			break
		}
		messages = append(messages, m)
		attempts = append(attempts, attempt)
	}
	if e == nil {
		e = rows.Err()
	}
	rows.Close()
	if e != nil {
		return e
	}
	for i, m := range messages {
		if err := ctx.Err(); err != nil {
			return err
		}
		body, err := src.GetMessage(ctx, a, m.Reference, r.BodyLimit)
		if err == nil && body.Reference != m.Reference {
			err = &mail.ReadFailure{Code: "reference_mismatch", Message: "Body reference mismatch"}
		}
		if err != nil {
			attempt := attempts[i] + 1
			if retry {
				attempt = 1
			}
			if saveErr := s.recordBodyFailure(context.WithoutCancel(ctx), m.Reference, err, attempt); saveErr != nil {
				return saveErr
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		if err = s.PutContent(ctx, body); err != nil {
			return err
		}
	}
	return nil
}

func verificationCheckpoint(p InventoryPage) string {
	if p.Complete {
		return "publish:"
	}
	return "verify:" + p.Cursor
}
