package imap

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	protocol "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/journal"
	"github.com/wkoch/correio-mcp/internal/mail"
)

var ErrOperationConflict = journal.ErrConflict
var ErrJournalRequired = errors.New("durable journal is required for writes")
var ErrOperationUncertain = errors.New("operation interrupted; reconciliation required")

func replayWrite[T any](ctx context.Context, s *Inspector, account, operation, kind string, args, intent any, run func() (T, error)) (T, error) {
	var zero T
	if s.journal == nil {
		return zero, ErrJournalRequired
	}
	raw, err := json.Marshal(intent)
	if err != nil {
		return zero, journal.ErrInvalid
	}
	r, err := s.journal.Execute(ctx, journal.Spec{AccountID: account, ID: operation, Kind: kind, Fingerprint: digest(args), Intent: raw}, func() journal.Outcome {
		out, err := run()
		if err != nil {
			return journal.Outcome{State: "failed", ErrorCode: writeErrorCode(err)}
		}
		raw, err := json.Marshal(out)
		if err != nil {
			return journal.Outcome{State: "uncertain", ErrorCode: "encoding_failed"}
		}
		state := "succeeded"
		switch v := any(out).(type) {
		case mail.FolderResult:
			if v.Status == "uncertain" {
				state = "uncertain"
			} else if v.Status == "failed" {
				state = "failed"
			}
		case mail.FlagsResult:
			for _, item := range v.Items {
				if item.Status == "uncertain" {
					state = "uncertain"
					break
				}
				if item.Status == "failed" || item.Status == "not_attempted" {
					state = "failed"
				}
			}
		}
		return journal.Outcome{State: state, Result: raw}
	})
	if err != nil {
		return zero, err
	}
	if len(r.Result) == 0 {
		if r.State == "uncertain" || r.State == "running" {
			return zero, ErrOperationUncertain
		}
		return zero, writeError(r.ErrorCode)
	}
	var out T
	if json.Unmarshal(r.Result, &out) != nil {
		return zero, journal.ErrStorage
	}
	return out, nil
}

var writeErrors = []struct {
	code string
	err  error
}{
	{"canceled", context.Canceled}, {"timeout", context.DeadlineExceeded},
	{"tls", ErrTLS}, {"connection", ErrConnection}, {"authentication", ErrAuthentication},
	{"protocol", ErrProtocol}, {"credentials", ErrCredentials}, {"read", ErrRead}, {"read_limit", ErrReadLimit},
}

func writeErrorCode(err error) string {
	for _, entry := range writeErrors {
		if errors.Is(err, entry.err) {
			return entry.code
		}
	}
	return "read"
}
func writeError(code string) error {
	for _, entry := range writeErrors {
		if entry.code == code {
			return entry.err
		}
	}
	return ErrRead
}

func (s *Inspector) CreateFolder(ctx context.Context, a config.Account, folder, operationID string) (mail.FolderResult, error) {
	if err := a.Validate(); err != nil {
		return mail.FolderResult{}, err
	}
	if err := mail.ValidateFolderWrite(a.ID, folder, operationID); err != nil {
		return mail.FolderResult{}, err
	}
	args := struct {
		Account      config.Account
		Kind, Folder string
	}{a, "create_folder", folder}
	return replayWrite(ctx, s, a.ID, operationID, "create_folder", args, struct {
		Folder string `json:"folder"`
	}{folder}, func() (mail.FolderResult, error) {
		out := mail.FolderResult{AccountID: a.ID, Folder: folder, OperationID: operationID}
		attempted := false
		_, err := s.withSession(ctx, a, func(ctx context.Context, c *imapclient.Client) error {
			exists, err := folderExists(ctx, c, folder)
			if err != nil {
				return err
			}
			if exists {
				out.Status = "already_exists"
				return nil
			}
			attempted = true
			createErr := c.Create(folder, nil).Wait()
			// A tagged failure can race with another creator. Verify exact existence.
			if createErr != nil {
				var status *protocol.Error
				if !errors.As(createErr, &status) {
					return createErr
				}
			}
			exists, err = folderExists(ctx, c, folder)
			if err != nil {
				return err
			}
			if exists {
				out.Status = "created"
				if createErr != nil {
					out.Status = "already_exists"
				}
				return nil
			}
			if createErr != nil {
				out.Status = "failed"
				out.Code = "create_rejected"
			} else {
				out.Status = "uncertain"
				out.Code = "verification_failed"
			}
			return nil
		})
		if out.Status != "" {
			return out, nil
		}
		if attempted {
			out.Status = "uncertain"
			out.Code = "response_lost"
			return out, nil
		}
		return mail.FolderResult{}, err
	})
}

func folderExists(ctx context.Context, c *imapclient.Client, name string) (bool, error) {
	// LIST patterns have wildcard semantics; enumerate and compare exact names.
	cmd := c.List("", "*", nil)
	exists := false
	count, total := 0, 0
	for item := cmd.Next(); item != nil; item = cmd.Next() {
		count++
		total += len(item.Mailbox)
		for _, attr := range item.Attrs {
			total += len(attr)
		}
		if count > 10000 || total > 1<<20 {
			done := make(chan struct{})
			go func() { c.Close(); close(done) }()
			cmd.Close()
			<-done
			return false, ErrReadLimit
		}
		if item.Mailbox == name {
			exists = true
			for _, attr := range item.Attrs {
				if strings.EqualFold(string(attr), "\\NonExistent") {
					exists = false
				}
			}
		}
	}
	if err := cmd.Close(); err != nil {
		return false, phaseError(ctx, err, ErrRead)
	}
	return exists, nil
}

func (s *Inspector) SetFlags(ctx context.Context, a config.Account, q mail.FlagChange) (mail.FlagsResult, error) {
	if err := a.Validate(); err != nil {
		return mail.FlagsResult{}, err
	}
	if err := q.Validate(a.ID); err != nil {
		return mail.FlagsResult{}, err
	}
	// Own the slices while the operation is queued or executing.
	q.References = append([]mail.Reference(nil), q.References...)
	q.Add = append([]string(nil), q.Add...)
	q.Remove = append([]string(nil), q.Remove...)
	args := struct {
		Account config.Account
		Kind    string
		Change  mail.FlagChange
	}{a, "set_flags", q}
	return replayWrite(ctx, s, a.ID, q.OperationID, "set_flags", args, q, func() (mail.FlagsResult, error) {
		out := mail.FlagsResult{OperationID: q.OperationID, Items: make([]mail.FlagResult, len(q.References))}
		for i, ref := range q.References {
			out.Items[i] = mail.FlagResult{Reference: ref, Status: "not_attempted", Code: "interrupted", Flags: []string{}}
		}
		checkpoint := func() error {
			raw, err := json.Marshal(out)
			if err != nil {
				return journal.ErrStorage
			}
			return s.journal.Checkpoint(a.ID, q.OperationID, raw)
		}
		_, err := s.withSession(ctx, a, func(ctx context.Context, c *imapclient.Client) error {
			for i, ref := range q.References {
				if err := checkpoint(); err != nil {
					return err
				}
				item := &out.Items[i]
				box, err := c.Select(ref.Folder, nil).Wait()
				if err != nil {
					return phaseError(ctx, err, ErrRead)
				}
				if box.UIDValidity != ref.UIDValidity {
					item.Status = "failed"
					item.Code = "stale_reference"
					continue
				}
				supported := true
				for _, group := range [][]string{q.Add, q.Remove} {
					for _, flag := range group {
						if !hasPermanentFlag(box.PermanentFlags, flag) {
							supported = false
						}
					}
				}
				if !supported {
					item.Status = "failed"
					item.Code = "unsupported_flags"
					continue
				}
				before, found, err := fetchFlags(ctx, c, ref.UID)
				if err != nil {
					return err
				}
				if !found {
					item.Status = "failed"
					item.Code = "message_not_found"
					continue
				}
				item.Flags = before
				if matchesFlags(before, q) {
					item.Status = "unchanged"
					item.Code = ""
					continue
				}
				// From the first STORE onwards, loss or rejection can leave a partial update.
				item.Status = "uncertain"
				item.Code = "write_not_verified"
				if err := checkpoint(); err != nil {
					return err
				}
				for _, step := range []struct {
					op    protocol.StoreFlagsOp
					flags []string
				}{{protocol.StoreFlagsAdd, q.Add}, {protocol.StoreFlagsDel, q.Remove}} {
					flags := []protocol.Flag{}
					for _, f := range step.flags {
						if containsFlag(before, f) != (step.op == protocol.StoreFlagsAdd) {
							flags = append(flags, protocol.Flag(f))
						}
					}
					if len(flags) == 0 {
						continue
					}
					cmd := c.Store(protocol.UIDSetNum(protocol.UID(ref.UID)), &protocol.StoreFlags{Op: step.op, Silent: true, Flags: flags}, nil)
					// Consume only expected metadata, never unsolicited body literals.
					for msg := cmd.Next(); msg != nil; msg = cmd.Next() {
						if _, err := collectMetadata(c, msg); err != nil {
							return err
						}
					}
					if err := cmd.Close(); err != nil {
						return phaseError(ctx, err, ErrRead)
					}
				}
				after, found, err := fetchFlags(ctx, c, ref.UID)
				if err != nil {
					return err
				}
				if !found {
					item.Code = "message_disappeared"
					continue
				}
				item.Flags = after
				if matchesFlags(after, q) {
					item.Status = "succeeded"
					item.Code = ""
				}
			}
			return checkpoint()
		})
		// Preserve verified and uncertain per-item outcomes, including logout failure.
		if err != nil {
			for _, item := range out.Items {
				if item.Status != "not_attempted" {
					return out, nil
				}
			}
			return mail.FlagsResult{}, err
		}
		return out, nil
	})
}
func hasPermanentFlag(flags []protocol.Flag, want string) bool {
	for _, f := range flags {
		if strings.EqualFold(string(f), want) {
			return true
		}
	}
	return false
}
func containsFlag(flags []string, want string) bool {
	for _, f := range flags {
		if strings.EqualFold(f, want) {
			return true
		}
	}
	return false
}
func matchesFlags(flags []string, q mail.FlagChange) bool {
	for _, f := range q.Add {
		if !containsFlag(flags, f) {
			return false
		}
	}
	for _, f := range q.Remove {
		if containsFlag(flags, f) {
			return false
		}
	}
	return true
}
func fetchFlags(ctx context.Context, c *imapclient.Client, uid uint32) ([]string, bool, error) {
	cmd := c.Fetch(protocol.UIDSetNum(protocol.UID(uid)), &protocol.FetchOptions{UID: true, Flags: true})
	flags := []string{}
	found := false
	for msg := cmd.Next(); msg != nil; msg = cmd.Next() {

		var gotUID protocol.UID
		var gotFlags []protocol.Flag
		haveFlags := false
		for item := msg.Next(); item != nil; item = msg.Next() {
			switch v := item.(type) {
			case imapclient.FetchItemDataUID:
				gotUID = v.UID
			case imapclient.FetchItemDataFlags:
				gotFlags = v.Flags
				haveFlags = true
			case imapclient.FetchItemDataBodySection:
				abortLiteral(c, v.Literal)
				return nil, false, ErrProtocol
			case imapclient.FetchItemDataBinarySection:
				abortLiteral(c, v.Literal)
				return nil, false, ErrProtocol
			}
		}
		if uint32(gotUID) != uid {
			continue
		}
		if !haveFlags || found {
			cmd.Close()
			return nil, false, ErrProtocol
		}
		found = true
		for _, f := range gotFlags {
			flags = append(flags, string(f))
		}
	}
	if err := cmd.Close(); err != nil {
		return nil, false, phaseError(ctx, err, ErrRead)
	}
	sort.Strings(flags)
	return flags, found, nil
}
