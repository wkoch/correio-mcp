// Package mirror stores private, untrusted observations independently of the
// operation journal. Remote absence is scoped to a successfully verified folder.
package mirror

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/wkoch/correio-mcp/internal/mail"
	"golang.org/x/sys/unix"
)

var ErrInput = errors.New("invalid mirror input")
var ErrBusy = errors.New("mirror account has an unfinished run; resume or abandon it")
var ErrIncomplete = errors.New("mirror scope incomplete or changed during collection")
var ErrStorage = errors.New("private mirror storage unavailable")

type Store struct {
	db  *sql.DB
	dir string
}

func id() string {
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b[:])
}
func stamp() string        { return time.Now().UTC().Format(time.RFC3339Nano) }
func encode(v any) string  { b, _ := json.Marshal(v); return string(b) }
func hash(v string) string { h := sha256.Sum256([]byte(v)); return hex.EncodeToString(h[:]) }

// Open refuses Git worktrees, symlinks, permissive files and foreign ownership.
// SQLite rollback journals inherit 0600 from the precreated database.
func Open(dir string) (*Store, error) {
	if !filepath.IsAbs(dir) {
		return nil, ErrStorage
	}
	if e := os.MkdirAll(dir, 0700); e != nil {
		return nil, ErrStorage
	}
	var st unix.Stat_t
	if unix.Lstat(dir, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&0777 != 0700 || int(st.Uid) != os.Getuid() {
		return nil, ErrStorage
	}
	canonical, e := filepath.EvalSymlinks(dir)
	if e != nil {
		return nil, ErrStorage
	}
	for p := canonical; ; p = filepath.Dir(p) {
		if _, e := os.Lstat(filepath.Join(p, ".git")); e == nil {
			return nil, ErrStorage
		}
		if filepath.Dir(p) == p {
			break
		}
	}
	path := filepath.Join(canonical, "mirror.sqlite3")
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		var side unix.Stat_t
		e := unix.Lstat(path+suffix, &side)
		if e != nil && e != unix.ENOENT {
			return nil, ErrStorage
		}
		if e == nil && (side.Mode&unix.S_IFMT != unix.S_IFREG || side.Mode&0777 != 0600 || int(side.Uid) != os.Getuid() || side.Nlink != 1) {
			return nil, ErrStorage
		}
	}

	fd, e := unix.Open(path, unix.O_RDWR|unix.O_CREAT|unix.O_NOFOLLOW, 0600)
	if e != nil {
		return nil, ErrStorage
	}
	e = unix.Fstat(fd, &st)
	unix.Close(fd)
	if e != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&0777 != 0600 || int(st.Uid) != os.Getuid() || st.Nlink != 1 {
		return nil, ErrStorage
	}
	db, e := sql.Open("sqlite3", (&url.URL{Scheme: "file", Path: path}).String()+"?_foreign_keys=on&_busy_timeout=1000&_journal_mode=DELETE&_synchronous=FULL")
	if e != nil {
		return nil, ErrStorage
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, dir: canonical}
	if e = s.migrate(); e != nil {
		db.Close()
		return nil, e
	}
	if _, e = db.Exec("PRAGMA temp_store=MEMORY; PRAGMA max_page_count=1048576"); e != nil {
		db.Close()
		return nil, ErrStorage
	}
	return s, nil
}
func (s *Store) Close() error { return s.db.Close() }
func (s *Store) migrate() error {
	var version int
	if e := s.db.QueryRow("PRAGMA user_version").Scan(&version); e != nil {
		return ErrStorage
	}
	if version > 2 {
		return errors.New("mirror schema newer than this binary")
	}
	if version == 2 {
		return nil
	}
	tx, e := s.db.Begin()
	if e != nil {
		return ErrStorage
	}
	defer tx.Rollback()
	if version == 0 {
		_, e = tx.Exec(schema)
		if e != nil {
			return e
		}
	}
	_, e = tx.Exec(bodySchema)
	if e != nil {
		return fmt.Errorf("mirror migration: %w", e)
	}
	return tx.Commit()
}

const schema = `
CREATE TABLE accounts(id TEXT PRIMARY KEY, remote_key TEXT NOT NULL DEFAULT '');
CREATE TABLE runs(id TEXT PRIMARY KEY, account TEXT NOT NULL REFERENCES accounts(id), state TEXT NOT NULL, policy TEXT NOT NULL, body_limit INTEGER NOT NULL, created TEXT NOT NULL, updated TEXT NOT NULL, error TEXT NOT NULL DEFAULT '');
CREATE UNIQUE INDEX active_account ON runs(account) WHERE state='paused';
CREATE TABLE scopes(run TEXT NOT NULL REFERENCES runs(id), folder TEXT NOT NULL, cursor TEXT NOT NULL DEFAULT '', validity INTEGER NOT NULL DEFAULT 0, complete INTEGER NOT NULL DEFAULT 0, verified INTEGER NOT NULL DEFAULT 0, published INTEGER NOT NULL DEFAULT 0, observed INTEGER NOT NULL DEFAULT 0, added INTEGER NOT NULL DEFAULT 0, changed INTEGER NOT NULL DEFAULT 0, absent INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(run,folder));
CREATE TABLE folders(account TEXT NOT NULL REFERENCES accounts(id), name TEXT NOT NULL, validity INTEGER NOT NULL, last_sync TEXT NOT NULL, checkpoint TEXT NOT NULL, PRIMARY KEY(account,name));
CREATE TABLE messages(id TEXT PRIMARY KEY);
CREATE TABLE occurrences(key TEXT PRIMARY KEY, account TEXT NOT NULL REFERENCES accounts(id), folder TEXT NOT NULL, validity INTEGER NOT NULL, uid INTEGER NOT NULL, local_id TEXT NOT NULL REFERENCES messages(id), summary TEXT NOT NULL, subject TEXT NOT NULL, message_id TEXT NOT NULL, date TEXT NOT NULL, internal_date TEXT NOT NULL, present INTEGER NOT NULL, observed_at TEXT NOT NULL, UNIQUE(account,folder,validity,uid));
CREATE INDEX occurrence_scope ON occurrences(account,folder,present);
CREATE INDEX occurrence_message ON occurrences(account,message_id);
CREATE TABLE content(occurrence TEXT PRIMARY KEY REFERENCES occurrences(key), data TEXT NOT NULL, body_hash TEXT NOT NULL, origin TEXT NOT NULL, observed_at TEXT NOT NULL);
CREATE TABLE participants(occurrence TEXT NOT NULL REFERENCES occurrences(key), role TEXT NOT NULL, address TEXT NOT NULL, PRIMARY KEY(occurrence,role,address));
CREATE TABLE annotations(local_id TEXT NOT NULL REFERENCES messages(id), name TEXT NOT NULL, value TEXT NOT NULL, PRIMARY KEY(local_id,name));
CREATE TABLE mappings(source TEXT NOT NULL, target TEXT NOT NULL, operation TEXT NOT NULL, PRIMARY KEY(source,target,operation));
CREATE TABLE relations(source TEXT NOT NULL REFERENCES messages(id), target TEXT NOT NULL REFERENCES messages(id), kind TEXT NOT NULL, certainty TEXT NOT NULL, evidence TEXT NOT NULL, PRIMARY KEY(source,target,kind,evidence));
CREATE TABLE changes(run TEXT NOT NULL, occurrence TEXT NOT NULL, kind TEXT NOT NULL, before_data TEXT, after_data TEXT, observed_at TEXT NOT NULL);
CREATE TABLE verification(run TEXT NOT NULL REFERENCES runs(id), folder TEXT NOT NULL, key TEXT NOT NULL, PRIMARY KEY(run,folder,key));
CREATE TABLE staging(run TEXT NOT NULL REFERENCES runs(id), folder TEXT NOT NULL, key TEXT NOT NULL, summary TEXT NOT NULL, PRIMARY KEY(run,folder,key));
CREATE VIRTUAL TABLE search USING fts4(key,subject,body,tokenize=unicode61);
PRAGMA user_version=1;
`

func key(r mail.Reference) string { return encode(r) }

type Scope struct {
	Verified  bool   `json:"verified"`
	LastSync  string `json:"last_valid_sync"`
	Folder    string `json:"folder"`
	Cursor    string `json:"checkpoint"`
	Validity  uint32 `json:"uid_validity"`
	Complete  bool   `json:"collected"`
	Published bool   `json:"published"`
	Observed  int    `json:"observed"`
	Added     int    `json:"added"`
	Changed   int    `json:"changed"`
	Absent    int    `json:"absent_from_folder"`
}
type Run struct {
	ImportedBodies        int                     `json:"imported_bodies"`
	FailedBodies          int                     `json:"failed_bodies"`
	BodyFailures          []BodyFailure           `json:"body_failures"`
	BodyFailuresTruncated bool                    `json:"body_failures_truncated"`
	Diagnostic            *VerificationDiagnostic `json:"diagnostic,omitempty"`
	PendingBodies         int                     `json:"pending_bodies"`
	Differences           []Difference            `json:"differences"`
	DifferencesTruncated  bool                    `json:"differences_truncated"`
	Ambiguities           []Relation              `json:"ambiguities"`
	AmbiguitiesTruncated  bool                    `json:"ambiguities_truncated"`
	ID                    string                  `json:"run_id"`
	Account               string                  `json:"account_id"`
	State                 string                  `json:"state"`
	Policy                string                  `json:"body_policy"`
	BodyLimit             int                     `json:"body_limit"`
	Created               string                  `json:"created_at"`
	Updated               string                  `json:"updated_at"`
	Error                 string                  `json:"error_code"`
	Scopes                []Scope                 `json:"scopes"`
	Strategy              string                  `json:"strategy"`
}

func (s *Store) Start(ctx context.Context, account string, folders []string, policy string, limit int) (Run, error) {
	if mail.ValidateAccountID(account) != nil || len(folders) == 0 || len(folders) > 1000 || (policy != "none" && policy != "missing") || limit < 1 || limit > 65536 {
		return Run{}, ErrInput
	}
	seen := map[string]bool{}
	for _, f := range folders {
		if f == "" || len(f) > 1024 || strings.ContainsAny(f, "\x00\r\n") || seen[f] {
			return Run{}, ErrInput
		}
		seen[f] = true
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return Run{}, e
	}
	defer tx.Rollback()
	if _, e = tx.ExecContext(ctx, "INSERT OR IGNORE INTO accounts(id) VALUES(?)", account); e != nil {
		return Run{}, e
	}
	var n int
	if e = tx.QueryRowContext(ctx, "SELECT count(*) FROM runs WHERE account=? AND state='paused'", account).Scan(&n); e != nil {
		return Run{}, e
	}
	if n > 0 {
		return Run{}, ErrBusy
	}
	r := Run{ID: id(), Account: account, State: "paused", Policy: policy, BodyLimit: limit, Created: stamp()}
	r.Updated = r.Created
	if _, e = tx.ExecContext(ctx, "INSERT INTO runs(id,account,state,policy,body_limit,created,updated) VALUES(?,?,?,?,?,?,?)", r.ID, account, r.State, policy, limit, r.Created, r.Updated); e != nil {
		return Run{}, e
	}
	for _, f := range folders {
		if _, e = tx.ExecContext(ctx, "INSERT INTO scopes(run,folder) VALUES(?,?)", r.ID, f); e != nil {
			return Run{}, e
		}
	}
	if e = tx.Commit(); e != nil {
		return Run{}, e
	}
	return s.Status(ctx, account, r.ID)
}
func (s *Store) Status(ctx context.Context, account, run string) (Run, error) {
	if run == "" {
		if e := s.db.QueryRowContext(ctx, "SELECT id FROM runs WHERE account=? ORDER BY created DESC,id DESC LIMIT 1", account).Scan(&run); e != nil {
			return Run{}, ErrInput
		}
	}

	r := Run{Scopes: []Scope{}, Strategy: "full UID inventory with verification; folder atomic; no server snapshot"}
	e := s.db.QueryRowContext(ctx, "SELECT id,account,state,policy,body_limit,created,updated,error FROM runs WHERE account=? AND id=?", account, run).Scan(&r.ID, &r.Account, &r.State, &r.Policy, &r.BodyLimit, &r.Created, &r.Updated, &r.Error)
	if e != nil {
		return r, e
	}
	// Older runs store a plain error code; structured diagnostics are additive.
	var failure struct {
		Code       string                  `json:"code"`
		Diagnostic *VerificationDiagnostic `json:"diagnostic"`
	}
	if json.Unmarshal([]byte(r.Error), &failure) == nil && failure.Code != "" {
		r.Error, r.Diagnostic = failure.Code, failure.Diagnostic
	}
	rows, e := s.db.QueryContext(ctx, "SELECT folder,cursor,validity,complete,verified,published,observed,added,changed,absent FROM scopes WHERE run=? ORDER BY folder", run)
	if e != nil {
		return r, e
	}
	defer rows.Close()
	for rows.Next() {
		var f Scope
		if e = rows.Scan(&f.Folder, &f.Cursor, &f.Validity, &f.Complete, &f.Verified, &f.Published, &f.Observed, &f.Added, &f.Changed, &f.Absent); e != nil {
			return r, e
		}
		r.Scopes = append(r.Scopes, f)
	}
	if e = rows.Err(); e != nil {
		return r, e
	}
	rows.Close()
	return r, s.details(ctx, &r)
}
func (s *Store) Stage(ctx context.Context, run, folder string, items []mail.MessageSummary, cursor string, validity uint32, complete bool) error {
	if validity == 0 {
		return ErrIncomplete
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var old uint32
	var published bool
	var account, state string
	if e = tx.QueryRowContext(ctx, "SELECT s.validity,s.published,r.account,r.state FROM scopes s JOIN runs r ON r.id=s.run WHERE s.run=? AND s.folder=?", run, folder).Scan(&old, &published, &account, &state); e != nil {
		return e
	}
	if published || state != "paused" || (old != 0 && old != validity) {
		return ErrIncomplete
	}
	for _, m := range items {
		if m.Reference.Validate() != nil || m.Reference.AccountID != account || m.Reference.Folder != folder || m.Reference.UIDValidity != validity {
			return ErrIncomplete
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO staging VALUES(?,?,?,?) ON CONFLICT(run,folder,key) DO UPDATE SET summary=excluded.summary", run, folder, key(m.Reference), encodeSummary(m)); e != nil {
			return e
		}
	}
	if _, e = tx.ExecContext(ctx, "UPDATE scopes SET cursor=?,validity=?,complete=?,verified=0,observed=(SELECT count(*) FROM staging WHERE run=? AND folder=?) WHERE run=? AND folder=?", cursor, validity, complete, run, folder, run, folder); e != nil {
		return e
	}
	var count, bytes int
	if e = tx.QueryRowContext(ctx, "SELECT count(*),COALESCE(sum(length(summary)),0) FROM staging WHERE run=? AND folder=?", run, folder).Scan(&count, &bytes); e != nil {
		return e
	}
	if count > 100000 || bytes > 64<<20 {
		return ErrIncomplete
	}
	return tx.Commit()
}
