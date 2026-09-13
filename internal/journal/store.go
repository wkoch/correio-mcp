// Package journal persists private operation intent before external effects.
package journal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wkoch/correio-mcp/internal/mail"
	"golang.org/x/sys/unix"
)

var (
	ErrStorage  = errors.New("journal unavailable or corrupt")
	ErrLocked   = errors.New("journal already open by another owner")
	ErrConflict = errors.New("operation id conflicts with stored intent")
	ErrNotFound = errors.New("operation not found")
	ErrExpired  = errors.New("plan expired")
	ErrInvalid  = errors.New("invalid journal operation")
)

const maxRecordBytes = 1 << 20
const maxRecords = 10000
const maxJournalBytes = 64 << 20

type Spec struct {
	AccountID   string          `json:"account_id"`
	ID          string          `json:"id"`
	Kind        string          `json:"kind"`
	Fingerprint string          `json:"fingerprint"`
	Intent      json.RawMessage `json:"intent"`
	ExpiresAt   time.Time       `json:"expires_at"`
}
type Outcome struct {
	State     string          `json:"state"`
	Result    json.RawMessage `json:"result,omitempty"`
	ErrorCode string          `json:"error_code,omitempty"`
}
type Record struct {
	Version int `json:"version"`
	Spec
	Outcome
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}
type Store struct {
	sizes            map[string]int
	totalBytes       int
	now              func() time.Time
	mu               sync.Mutex
	dir              string
	lock             *os.File
	records          map[string]Record
	active           map[string]chan struct{}
	closed, poisoned bool
	persist          func(Record) error // injected disk failures in tests only
}

func key(account, id string) string {
	sum := sha256.Sum256([]byte(account + "\x00" + id))
	return hex.EncodeToString(sum[:])
}
func valid(s Spec) bool {
	_, err := hex.DecodeString(s.Fingerprint)
	return mail.ValidateAccountID(s.AccountID) == nil && mail.ValidateAccountID(s.ID) == nil && mail.ValidateAccountID(s.Kind) == nil && len(s.Fingerprint) == 64 && err == nil && len(s.Intent) <= maxRecordBytes/2 && json.Valid(s.Intent)
}
func clone(r Record) Record {
	r.Intent = bytes.Clone(r.Intent)
	r.Result = bytes.Clone(r.Result)
	return r
}
func same(a, b Spec) bool {
	return a.AccountID == b.AccountID && a.ID == b.ID && a.Kind == b.Kind && a.Fingerprint == b.Fingerprint && bytes.Equal(a.Intent, b.Intent) && a.ExpiresAt.Equal(b.ExpiresAt)
}
func privateFile(path string, create bool) (*os.File, error) {
	flags := unix.O_RDWR | unix.O_NOFOLLOW | unix.O_CLOEXEC
	if create {
		flags |= unix.O_CREAT
	}
	fd, err := unix.Open(path, flags, 0600)
	if err != nil {
		return nil, ErrStorage
	}
	f := os.NewFile(uintptr(fd), path)
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&0777 != 0600 || int(st.Uid) != os.Getuid() || st.Nlink != 1 {
		f.Close()
		return nil, ErrStorage
	}
	return f, nil
}
func Open(dir string) (*Store, error) {
	if dir == "" {
		return nil, ErrStorage
	}
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return nil, ErrStorage
	}
	var st unix.Stat_t
	if unix.Lstat(dir, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&0777 != 0700 || int(st.Uid) != os.Getuid() {
		return nil, ErrStorage
	}
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, ErrStorage
	}
	parent, err := os.Open(filepath.Dir(dir))
	if err != nil {
		return nil, ErrStorage
	}
	syncErr := parent.Sync()
	parent.Close()
	if syncErr != nil {
		return nil, ErrStorage
	}
	lock, err := privateFile(filepath.Join(dir, "lock"), true)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		lock.Close()
		return nil, ErrLocked
	}
	s := &Store{now: time.Now, dir: dir, lock: lock, records: map[string]Record{}, sizes: map[string]int{}, active: map[string]chan struct{}{}}
	s.persist = s.write
	fail := func() (*Store, error) { s.Close(); return nil, ErrStorage }
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fail()
	}
	for _, e := range entries {
		if e.Name() == "lock" || strings.HasPrefix(e.Name(), ".pending-") {
			continue
		}
		if !strings.HasSuffix(e.Name(), ".json") || len(e.Name()) != 69 || len(s.records) >= maxRecords {
			return fail()
		}
		f, err := privateFile(filepath.Join(dir, e.Name()), false)
		if err != nil {
			return fail()
		}
		raw, err := io.ReadAll(io.LimitReader(f, maxRecordBytes+1))
		f.Close()
		if err != nil || len(raw) > maxRecordBytes || s.totalBytes+len(raw) > maxJournalBytes {
			return fail()
		}
		var r Record
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if dec.Decode(&r) != nil || dec.Decode(new(any)) != io.EOF || r.Version != 1 || !valid(r.Spec) || key(r.AccountID, r.ID)+".json" != e.Name() || r.CreatedAt.IsZero() || r.UpdatedAt.IsZero() {
			return fail()
		}
		switch r.State {
		case "planned", "running", "succeeded", "failed", "uncertain", "undone":
		default:
			return fail()
		}
		if r.State == "running" {
			r.State = "uncertain"
			r.ErrorCode = "interrupted"
			r.UpdatedAt = s.now().UTC()
			if s.persist(r) != nil {
				return fail()
			}
		}
		s.records[key(r.AccountID, r.ID)] = r
		encoded, _ := json.Marshal(r)
		s.sizes[key(r.AccountID, r.ID)] = len(encoded)
		s.totalBytes += len(encoded)
	}
	return s, nil
}
func (s *Store) write(r Record) error {
	raw, err := json.Marshal(r)
	if err != nil || len(raw) > maxRecordBytes || s.totalBytes+len(raw) > maxJournalBytes {
		return ErrStorage
	}
	f, err := os.CreateTemp(s.dir, ".pending-")
	if err != nil {
		return ErrStorage
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return ErrStorage
	}
	if os.Rename(name, filepath.Join(s.dir, key(r.AccountID, r.ID)+".json")) != nil {
		return ErrStorage
	}
	dir, err := os.Open(s.dir)
	if err != nil {
		return ErrStorage
	}
	defer dir.Close()
	if dir.Sync() != nil {
		return ErrStorage
	}
	return nil
}
func (s *Store) save(r Record) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return ErrStorage
	}
	k := key(r.AccountID, r.ID)
	if s.totalBytes-s.sizes[k]+len(raw) > maxJournalBytes {
		s.poisoned = true
		return ErrStorage
	}
	if s.persist(r) != nil {
		s.poisoned = true
		return ErrStorage
	}
	s.records[k] = clone(r)
	s.totalBytes += len(raw) - s.sizes[k]
	s.sizes[k] = len(raw)
	return nil
}
func (s *Store) Get(account, id string) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.poisoned {
		return Record{}, ErrStorage
	}
	r, ok := s.records[key(account, id)]
	if !ok {
		return Record{}, ErrNotFound
	}
	return clone(r), nil
}
func (s *Store) Plan(p Spec) (Record, error) {
	if !valid(p) || (p.Kind != "move_plan" && p.Kind != "draft_plan") {
		return Record{}, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.poisoned {
		return Record{}, ErrStorage
	}
	if r, ok := s.records[key(p.AccountID, p.ID)]; ok {
		if !same(r.Spec, p) {
			return Record{}, ErrConflict
		}
		return clone(r), nil
	}
	if !p.ExpiresAt.After(s.now()) {
		return Record{}, ErrExpired
	}
	if len(s.records) >= maxRecords {
		return Record{}, ErrStorage
	}
	now := s.now().UTC()
	r := Record{Version: 1, Spec: p, Outcome: Outcome{State: "planned"}, CreatedAt: now, UpdatedAt: now}
	if err := s.save(r); err != nil {
		return Record{}, err
	}
	return clone(r), nil
}
func (s *Store) Execute(ctx context.Context, p Spec, run func() Outcome) (Record, error) {
	if p.Kind == "move_plan" || p.Kind == "draft_plan" {
		return Record{}, ErrInvalid
	}
	return s.execute(ctx, p, false, func(Record) Outcome { return run() })
}

// Apply claims an immutable unexpired plan once. P9 supplies the actual executor.
func (s *Store) Apply(ctx context.Context, account, id string, run func(Record) Outcome) (Record, error) {
	r, err := s.Get(account, id)
	if err != nil {
		return Record{}, err
	}
	if r.Kind != "move_plan" && r.Kind != "draft_plan" {
		return Record{}, ErrInvalid
	}
	return s.execute(ctx, r.Spec, true, run)
}
func (s *Store) execute(ctx context.Context, p Spec, plan bool, run func(Record) Outcome) (Record, error) {
	p.Intent = bytes.Clone(p.Intent)
	if !valid(p) {
		return Record{}, ErrInvalid
	}
	if ctx.Err() != nil {
		return Record{}, ctx.Err()
	}
	k := key(p.AccountID, p.ID)
	s.mu.Lock()
	if s.closed || s.poisoned {
		s.mu.Unlock()
		return Record{}, ErrStorage
	}
	if done := s.active[k]; done != nil {
		r := s.records[k]
		s.mu.Unlock()
		if !same(r.Spec, p) {
			return Record{}, ErrConflict
		}
		select {
		case <-done:
			return s.Get(p.AccountID, p.ID)
		case <-ctx.Done():
			return Record{}, ctx.Err()
		}
	}
	r, exists := s.records[k]
	if exists {
		if !same(r.Spec, p) {
			s.mu.Unlock()
			return Record{}, ErrConflict
		}
		if !plan || r.State != "planned" {
			s.mu.Unlock()
			return clone(r), nil
		}
		if !r.ExpiresAt.After(s.now()) {
			s.mu.Unlock()
			return Record{}, ErrExpired
		}
	} else {
		if plan || len(s.records) >= maxRecords {
			s.mu.Unlock()
			return Record{}, ErrStorage
		}
		r = Record{Version: 1, Spec: p, CreatedAt: s.now().UTC()}
	}
	r.State = "running"
	r.UpdatedAt = s.now().UTC()
	if err := s.save(r); err != nil {
		s.mu.Unlock()
		return Record{}, err
	}
	done := make(chan struct{})
	s.active[k] = done
	s.mu.Unlock()
	outcome := run(clone(r))
	s.mu.Lock()
	defer s.mu.Unlock()
	defer close(done)
	defer delete(s.active, k)
	if outcome.State != "succeeded" && outcome.State != "failed" && outcome.State != "uncertain" {
		outcome = Outcome{State: "uncertain", ErrorCode: "invalid_completion"}
	}
	if len(outcome.Result) > 0 && !json.Valid(outcome.Result) {
		outcome = Outcome{State: "uncertain", ErrorCode: "invalid_completion"}
	}
	r.Outcome = outcome
	r.UpdatedAt = s.now().UTC()
	if err := s.save(r); err != nil {
		return Record{}, err
	}
	return clone(r), nil
}
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	if len(s.active) > 0 {
		return ErrLocked
	}
	s.closed = true
	if s.lock == nil {
		return nil
	}
	err := s.lock.Close()
	if err != nil {
		return ErrStorage
	}
	return nil
}

// Checkpoint records per-item progress without making a running operation replayable.
func (s *Store) Checkpoint(account, id string, result json.RawMessage) error {
	if !json.Valid(result) {
		return ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.poisoned {
		return ErrStorage
	}
	k := key(account, id)
	r, ok := s.records[k]
	if !ok || r.State != "running" || s.active[k] == nil {
		return ErrInvalid
	}
	r.Result = bytes.Clone(result)
	r.UpdatedAt = s.now().UTC()
	return s.save(r)
}
