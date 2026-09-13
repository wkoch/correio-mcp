package cli

import (
	"context"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/imap"
	"github.com/wkoch/correio-mcp/internal/mail"
	"github.com/wkoch/correio-mcp/internal/mcpserver"
)

func draftCall[T any](ctx context.Context, r *sessionReader, call func(mcpserver.Drafter) (T, error)) (T, error) {
	return sessionCall(ctx, r, func(b backend) (T, error) {
		d, ok := b.(mcpserver.Drafter)
		if !ok {
			var zero T
			return zero, imap.ErrDraftUnsupported
		}
		return call(d)
	})
}
func (r *sessionReader) DraftSettings(ctx context.Context, a config.Account, f string) (mail.DraftSettings, error) {
	return draftCall(ctx, r, func(d mcpserver.Drafter) (mail.DraftSettings, error) { return d.DraftSettings(ctx, a, f) })
}
func (r *sessionReader) PlanDraft(ctx context.Context, a config.Account, q mail.DraftRequest) (mail.DraftPlan, error) {
	return draftCall(ctx, r, func(d mcpserver.Drafter) (mail.DraftPlan, error) { return d.PlanDraft(ctx, a, q) })
}
func (r *sessionReader) ApplyDraft(ctx context.Context, a config.Account, id, hash string) (mail.DraftResult, error) {
	return draftCall(ctx, r, func(d mcpserver.Drafter) (mail.DraftResult, error) { return d.ApplyDraft(ctx, a, id, hash) })
}
func (r *sessionReader) GetDraft(ctx context.Context, a config.Account, ref mail.Reference) (mail.DraftSnapshot, error) {
	return draftCall(ctx, r, func(d mcpserver.Drafter) (mail.DraftSnapshot, error) { return d.GetDraft(ctx, a, ref) })
}
func (r *sessionReader) ReconcileDraft(ctx context.Context, a config.Account, id string) (mail.DraftResult, error) {
	return draftCall(ctx, r, func(d mcpserver.Drafter) (mail.DraftResult, error) { return d.ReconcileDraft(ctx, a, id) })
}
