package imap

import (
	"context"
	"encoding/json"

	protocol "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/journal"
	"github.com/wkoch/correio-mcp/internal/mail"
)

// ApplyMoves prefers explicitly advertised UID MOVE, otherwise uses individually
// checkpointed UIDPLUS commands. A persisted operation is never blindly retried.
func (s *Inspector) ApplyMoves(ctx context.Context, a config.Account, id string) (mail.MovesResult, error) {
	if err := a.Validate(); err != nil {
		return mail.MovesResult{}, err
	}
	if mail.ValidateAccountID(id) != nil {
		return mail.MovesResult{}, mail.ErrInvalidWrite
	}
	if s.journal == nil {
		return mail.MovesResult{}, ErrJournalRequired
	}
	record, err := s.journal.Get(a.ID, id)
	if err != nil {
		return mail.MovesResult{}, err
	}
	var plan mail.MovePlan
	if record.Kind != "move_plan" || json.Unmarshal(record.Intent, &plan) != nil || plan.PlanID != id || plan.AccountID != a.ID || mail.ValidateMoves(a.ID, plan.Items) != nil {
		return mail.MovesResult{}, journal.ErrInvalid
	}
	if record.Fingerprint != digest(struct {
		Account config.Account
		Items   []mail.MoveItem
	}{a, plan.Items}) {
		return mail.MovesResult{}, journal.ErrConflict
	}
	record, err = s.journal.Apply(ctx, a.ID, id, func(journal.Record) journal.Outcome {
		return s.executeMoves(ctx, a, id, plan.Items, nil)
	})
	if err != nil {
		return mail.MovesResult{}, err
	}
	if len(record.Result) == 0 {
		return mail.MovesResult{}, ErrOperationUncertain
	}
	var out mail.MovesResult
	if json.Unmarshal(record.Result, &out) != nil {
		return mail.MovesResult{}, journal.ErrStorage
	}
	return out, nil
}

func safeMoveAvailable(c *imapclient.Client) bool {
	caps := c.Caps()
	_, move := caps[protocol.CapMove]
	_, uidplus := caps[protocol.CapUIDPlus]
	return move || uidplus
}

func singleUID(set protocol.NumSet) (uint32, bool) {
	uids, ok := set.(protocol.UIDSet)
	if !ok || len(uids) != 1 || uids[0].Start == 0 || uids[0].Start != uids[0].Stop {
		return 0, false
	}
	return uint32(uids[0].Start), true
}

// executeMoves runs only inside a durable journal claim.
func (s *Inspector) executeMoves(ctx context.Context, a config.Account, id string, items []mail.MoveItem, conditions []undoCondition) journal.Outcome {
	out := mail.MovesResult{OperationID: id, Items: make([]mail.MoveResult, len(items))}
	for i, item := range items {
		out.Items[i] = mail.MoveResult{Reference: item.Reference, Status: "not_attempted", Code: "interrupted"}
	}
	if conditions != nil {
		eligible := false
		for i, condition := range conditions {
			if condition.Code == "" {
				eligible = true
			} else {
				out.Items[i].Status, out.Items[i].Code = "failed", condition.Code
			}
		}
		if !eligible {
			raw, _ := json.Marshal(out)
			return journal.Outcome{State: "failed", Result: raw}
		}
	}
	checkpoint := func() error {
		raw, err := json.Marshal(out)
		if err != nil {
			return journal.ErrStorage
		}
		return s.journal.Checkpoint(a.ID, id, raw)
	}
	_, runErr := s.withSession(ctx, a, func(ctx context.Context, c *imapclient.Client) error {
		for i, item := range items {
			result := &out.Items[i]
			if conditions != nil {
				condition := conditions[i]
				if condition.Code != "" {
					result.Status, result.Code = "failed", condition.Code
					continue
				}
				observed, err := observeReference(ctx, c, condition.Original)
				if err != nil {
					return err
				}
				if observed.State != "absent" {
					result.Status, result.Code = "failed", "original_"+observed.State
					continue
				}
			}
			// Do not use Caps.Has: IMAP4rev2 implies MOVE there. Requiring an explicit
			// entry also prevents the library's COPY/STORE/general EXPUNGE fallback.
			if !safeMoveAvailable(c) {
				result.Status, result.Code = "failed", "safe_move_unavailable"
				continue
			}
			destination, err := c.Select(item.Destination, &protocol.SelectOptions{ReadOnly: true}).Wait()
			if err != nil {
				result.Status, result.Code = "failed", "destination_unavailable"
				return phaseError(ctx, err, ErrRead)
			}
			if conditions != nil && destination.UIDValidity != conditions[i].Original.UIDValidity {
				result.Status, result.Code = "failed", "original_stale"
				continue
			}
			source, err := c.Select(item.Reference.Folder, nil).Wait()
			if err != nil {
				return phaseError(ctx, err, ErrRead)
			}
			if source.UIDValidity != item.Reference.UIDValidity {
				result.Status, result.Code = "failed", "stale_reference"
				continue
			}
			flags, found, err := fetchFlags(ctx, c, item.Reference.UID)
			if err != nil {
				return err
			}
			if !found {
				result.Status, result.Code = "failed", "message_not_found"
				continue
			}
			if conditions != nil && containsFlag(flags, string(protocol.FlagDeleted)) {
				result.Status, result.Code = "failed", "destination_deleted"
				continue
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// SELECT/FETCH can refresh capabilities through unsolicited responses.
			// Check again after preflight before allowing the library to write.
			if !safeMoveAvailable(c) {
				result.Status, result.Code = "failed", "safe_move_unavailable"
				continue
			}
			var moved *imapclient.MoveData
			if _, native := c.Caps()[protocol.CapMove]; native {
				result.Status, result.Code = "uncertain", "move_not_verified"
				if err := checkpoint(); err != nil {
					return err
				}
				moved, err = c.Move(protocol.UIDSetNum(protocol.UID(item.Reference.UID)), item.Destination).Wait()
			} else {
				if !hasPermanentFlag(source.PermanentFlags, string(protocol.FlagDeleted)) {
					result.Status, result.Code = "failed", "unsupported_flags"
					continue
				}
				moved, err = copyAndRemove(ctx, c, item, destination.UIDValidity, result, checkpoint)
			}
			if err != nil {
				return phaseError(ctx, err, ErrRead)
			}
			if moved == nil {
				continue
			}
			src, srcOK := singleUID(moved.SourceUIDs)
			dst, dstOK := singleUID(moved.DestUIDs)
			if !srcOK || !dstOK || src != item.Reference.UID || moved.UIDValidity == 0 || moved.UIDValidity != destination.UIDValidity {
				result.Code = "destination_not_verified"
				if err := checkpoint(); err != nil {
					return err
				}
				continue
			}
			// Preserve the server mapping even if subsequent verification is interrupted.
			result.Destination = &mail.Reference{AccountID: a.ID, Folder: item.Destination, UIDValidity: moved.UIDValidity, UID: dst}
			if err := checkpoint(); err != nil {
				return err
			}
			_, found, err = fetchFlags(ctx, c, item.Reference.UID)
			if err != nil {
				return err
			}
			if found {
				result.Code = "source_still_present"
				continue
			}
			box, err := c.Select(item.Destination, &protocol.SelectOptions{ReadOnly: true}).Wait()
			if err != nil {
				return phaseError(ctx, err, ErrRead)
			}
			if box.UIDValidity != moved.UIDValidity {
				result.Code = "destination_changed"
				continue
			}
			_, found, err = fetchFlags(ctx, c, dst)
			if err != nil {
				return err
			}
			if !found {
				result.Code = "destination_missing"
				continue
			}
			result.Status, result.Code = "succeeded", ""
			if err := checkpoint(); err != nil {
				return err
			}
		}
		return checkpoint()
	})
	state := "succeeded"
	for _, item := range out.Items {
		if item.Status == "uncertain" {
			state = "uncertain"
			break
		}
		if item.Status != "succeeded" {
			state = "failed"
		}
	}
	raw, _ := json.Marshal(out)
	outcome := journal.Outcome{State: state, Result: raw}
	if runErr != nil {
		outcome.ErrorCode = writeErrorCode(runErr)
	}
	return outcome
}
