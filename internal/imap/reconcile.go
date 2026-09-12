package imap

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	protocol "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/journal"
	"github.com/wkoch/correio-mcp/internal/mail"
)

// ReconcileMoves observes recorded identities without resuming an interrupted
// write or changing its durable replay outcome. Observations are not atomic.
func (s *Inspector) ReconcileMoves(ctx context.Context, a config.Account, id string) (mail.MoveReconciliation, error) {
	if err := ctx.Err(); err != nil {
		return mail.MoveReconciliation{}, err
	}
	if err := a.Validate(); err != nil {
		return mail.MoveReconciliation{}, err
	}
	if mail.ValidateAccountID(id) != nil {
		return mail.MoveReconciliation{}, mail.ErrInvalidWrite
	}
	if s.journal == nil {
		return mail.MoveReconciliation{}, ErrJournalRequired
	}
	record, err := s.journal.Get(a.ID, id)
	if err != nil {
		return mail.MoveReconciliation{}, err
	}
	var plan mail.MovePlan
	if record.Kind != "move_plan" || json.Unmarshal(record.Intent, &plan) != nil || plan.PlanID != id || plan.AccountID != a.ID || mail.ValidateMoves(a.ID, plan.Items) != nil {
		return mail.MoveReconciliation{}, journal.ErrInvalid
	}
	if record.Fingerprint != digest(struct {
		Account config.Account
		Items   []mail.MoveItem
	}{a, plan.Items}) {
		return mail.MoveReconciliation{}, journal.ErrConflict
	}
	if record.State == "running" {
		return mail.MoveReconciliation{}, ErrOperationUncertain
	}
	if record.State == "planned" {
		return mail.MoveReconciliation{}, mail.ErrInvalidWrite
	}
	var previous mail.MovesResult
	if len(record.Result) > 0 {
		if json.Unmarshal(record.Result, &previous) != nil || previous.OperationID != id || len(previous.Items) != len(plan.Items) {
			return mail.MoveReconciliation{}, journal.ErrStorage
		}
	}
	out := mail.MoveReconciliation{OperationID: id, Items: make([]mail.MoveObservation, len(plan.Items))}
	for i, item := range plan.Items {
		out.Items[i] = mail.MoveObservation{Reference: item.Reference, Source: mail.ReferenceObservation{State: "unknown"}, Target: mail.ReferenceObservation{State: "unmapped"}, State: "unresolved"}
		if len(previous.Items) == 0 {
			continue
		}
		old := previous.Items[i]
		if old.Reference != item.Reference {
			return mail.MoveReconciliation{}, journal.ErrStorage
		}
		if old.Destination != nil {
			ref := *old.Destination
			if ref.Validate() != nil || ref.AccountID != a.ID || ref.Folder != item.Destination {
				return mail.MoveReconciliation{}, journal.ErrStorage
			}
			out.Items[i].Destination = &ref
		}
	}
	_, err = s.withSession(ctx, a, func(ctx context.Context, c *imapclient.Client) error {
		for i := range out.Items {
			item := &out.Items[i]
			item.Source, err = observeReference(ctx, c, item.Reference)
			if err != nil {
				return err
			}
			if item.Destination == nil {
				continue
			}
			item.Target, err = observeReference(ctx, c, *item.Destination)
			if err != nil {
				return err
			}
			switch {
			case item.Source.State == "absent" && item.Target.State == "present":
				item.State = "moved"
			case item.Source.State == "present" && item.Target.State == "present":
				item.State = "copy_present"
			case item.Source.State == "present" && item.Target.State == "absent":
				item.State = "source_only"
			case item.Source.State == "absent" && item.Target.State == "absent":
				item.State = "missing"
			}
		}
		return nil
	})
	if err != nil {
		return mail.MoveReconciliation{}, err
	}
	out.CheckedAt = time.Now().UTC()
	return out, nil
}

func observeReference(ctx context.Context, c *imapclient.Client, ref mail.Reference) (mail.ReferenceObservation, error) {
	box, err := c.Select(ref.Folder, &protocol.SelectOptions{ReadOnly: true}).Wait()
	if err != nil {
		var status *protocol.Error
		if errors.As(err, &status) {
			return mail.ReferenceObservation{State: "unavailable"}, nil
		}
		return mail.ReferenceObservation{}, phaseError(ctx, err, ErrRead)
	}
	if box.UIDValidity != ref.UIDValidity {
		return mail.ReferenceObservation{State: "stale"}, nil
	}
	flags, found, err := fetchFlags(ctx, c, ref.UID)
	if err != nil {
		return mail.ReferenceObservation{}, err
	}
	if !found {
		return mail.ReferenceObservation{State: "absent"}, nil
	}
	return mail.ReferenceObservation{State: "present", Deleted: containsFlag(flags, string(protocol.FlagDeleted))}, nil
}
