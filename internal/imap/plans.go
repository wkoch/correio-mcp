package imap

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/journal"
	"github.com/wkoch/correio-mcp/internal/mail"
)

func (s *Inspector) PlanMoves(ctx context.Context, a config.Account, items []mail.MoveItem) (mail.MovePlan, error) {
	if err := ctx.Err(); err != nil {
		return mail.MovePlan{}, err
	}
	if err := a.Validate(); err != nil {
		return mail.MovePlan{}, err
	}
	if err := mail.ValidateMoves(a.ID, items); err != nil {
		return mail.MovePlan{}, err
	}
	if s.journal == nil {
		return mail.MovePlan{}, ErrJournalRequired
	}
	items = append([]mail.MoveItem(nil), items...)
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return mail.MovePlan{}, journal.ErrStorage
	}
	p := mail.MovePlan{PlanID: hex.EncodeToString(random[:]), AccountID: a.ID, Items: items, ExpiresAt: time.Now().UTC().Add(15 * time.Minute), Warnings: []string{"Plan only: no messages moved. Account, UIDVALIDITY, message existence, destination and safe MOVE/UIDPLUS support must be verified at apply time."}}
	raw, err := json.Marshal(p)
	if err != nil {
		return mail.MovePlan{}, journal.ErrInvalid
	}
	_, err = s.journal.Plan(journal.Spec{AccountID: a.ID, ID: p.PlanID, Kind: "move_plan", Fingerprint: digest(struct {
		Account config.Account
		Items   []mail.MoveItem
	}{a, items}), Intent: raw, ExpiresAt: p.ExpiresAt})
	if err != nil {
		return mail.MovePlan{}, err
	}
	return p, nil
}
func (s *Inspector) OperationStatus(ctx context.Context, a config.Account, id string) (mail.OperationStatus, error) {
	if err := ctx.Err(); err != nil {
		return mail.OperationStatus{}, err
	}
	if mail.ValidateAccountID(a.ID) != nil || mail.ValidateAccountID(id) != nil {
		return mail.OperationStatus{}, mail.ErrInvalidWrite
	}
	if s.journal == nil {
		return mail.OperationStatus{}, ErrJournalRequired
	}
	r, err := s.journal.Get(a.ID, id)
	if err != nil {
		return mail.OperationStatus{}, err
	}
	out := mail.OperationStatus{OperationID: id, AccountID: a.ID, Kind: r.Kind, State: r.State, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, ExpiresAt: r.ExpiresAt, Expired: !r.ExpiresAt.IsZero() && !r.ExpiresAt.After(time.Now()), ErrorCode: r.ErrorCode}
	if len(r.Result) > 0 && json.Unmarshal(r.Result, &out.Result) != nil {
		return mail.OperationStatus{}, journal.ErrStorage
	}
	if r.Kind == "draft_plan" {
		var intent draftIntent
		if json.Unmarshal(r.Intent, &intent) != nil {
			return mail.OperationStatus{}, journal.ErrStorage
		}
		out.DraftPlan = &intent.Plan
	}
	if r.Kind == "move_plan" {
		var p mail.MovePlan
		if json.Unmarshal(r.Intent, &p) != nil {
			return mail.OperationStatus{}, journal.ErrStorage
		}
		out.Plan = &p
	}
	return out, nil
}
