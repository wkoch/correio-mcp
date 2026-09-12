package imap

import (
	"context"
	"encoding/json"

	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/journal"
	"github.com/wkoch/correio-mcp/internal/mail"
)

type undoCondition struct {
	Original mail.Reference
	Code     string
}

func undoOperationID(original string) string { return "undo-" + digest(original)[:32] }

// UndoMoves compensates confirmed items once, preserving the original history.
// Uncertain items require manual recovery; read-only observations do not authorize
// repeating or reversing an unconfirmed write.
func (s *Inspector) UndoMoves(ctx context.Context, a config.Account, id string) (mail.MovesResult, error) {
	if err := ctx.Err(); err != nil {
		return mail.MovesResult{}, err
	}
	if err := a.Validate(); err != nil {
		return mail.MovesResult{}, err
	}
	if mail.ValidateAccountID(id) != nil {
		return mail.MovesResult{}, mail.ErrInvalidWrite
	}
	if s.journal == nil {
		return mail.MovesResult{}, ErrJournalRequired
	}
	original, err := s.journal.Get(a.ID, id)
	if err != nil {
		return mail.MovesResult{}, err
	}
	var plan mail.MovePlan
	if original.Kind != "move_plan" || json.Unmarshal(original.Intent, &plan) != nil || plan.PlanID != id || plan.AccountID != a.ID || mail.ValidateMoves(a.ID, plan.Items) != nil {
		return mail.MovesResult{}, journal.ErrInvalid
	}
	if original.Fingerprint != digest(struct {
		Account config.Account
		Items   []mail.MoveItem
	}{a, plan.Items}) {
		return mail.MovesResult{}, journal.ErrConflict
	}
	if original.State == "planned" {
		return mail.MovesResult{}, mail.ErrInvalidWrite
	}
	if original.State == "running" {
		return mail.MovesResult{}, ErrOperationUncertain
	}
	var previous mail.MovesResult
	if len(original.Result) > 0 && (json.Unmarshal(original.Result, &previous) != nil || previous.OperationID != id || len(previous.Items) != len(plan.Items)) {
		return mail.MovesResult{}, journal.ErrStorage
	}
	items := make([]mail.MoveItem, len(plan.Items))
	conditions := make([]undoCondition, len(plan.Items))
	seen := map[mail.Reference]bool{}
	for i, item := range plan.Items {
		items[i] = item
		conditions[i] = undoCondition{Original: item.Reference, Code: "move_not_confirmed"}
		if len(previous.Items) == 0 {
			continue
		}
		old := previous.Items[i]
		if old.Reference != item.Reference {
			return mail.MovesResult{}, journal.ErrStorage
		}
		if old.Destination != nil {
			ref := *old.Destination
			if ref.Validate() != nil || ref.AccountID != a.ID || ref.Folder != item.Destination || seen[ref] {
				return mail.MovesResult{}, journal.ErrStorage
			}
			seen[ref] = true
			items[i] = mail.MoveItem{Reference: ref, Destination: item.Reference.Folder}
		}
		if old.Status == "succeeded" {
			if old.Destination == nil {
				conditions[i].Code = "destination_unmapped"
			} else {
				conditions[i].Code = ""
			}
		}
	}
	intent, err := json.Marshal(struct {
		OriginalID string
		Items      []mail.MoveItem
		Conditions []undoCondition
	}{id, items, conditions})
	if err != nil {
		return mail.MovesResult{}, journal.ErrStorage
	}
	operationID := undoOperationID(id)
	record, err := s.journal.Execute(ctx, journal.Spec{AccountID: a.ID, ID: operationID, Kind: "undo_moves", Fingerprint: digest(struct {
		Account config.Account
		Intent  json.RawMessage
	}{a, intent}), Intent: intent}, func() journal.Outcome {
		return s.executeMoves(ctx, a, operationID, items, conditions)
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
