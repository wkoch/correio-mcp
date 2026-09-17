package cli

import (
	"context"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/mirror"
)

// Existing session lock also serializes the mirror against remote writes and
// other MCP processes. Configuration is freshly validated by sessionCall.
func mirrorCall[T any](ctx context.Context, r *sessionReader, fn func(*mirror.Store, backend) (T, error)) (T, error) {
	return sessionCall(ctx, r, func(b backend) (T, error) {
		var zero T
		s, e := mirror.Open(r.dir)
		if e != nil {
			return zero, e
		}
		defer s.Close()
		for _, a := range r.cfg.Accounts {
			if e = s.BindAccount(ctx, a); e != nil {
				return zero, e
			}
		}
		return fn(s, b)
	})
}
func (r *sessionReader) SyncAccount(ctx context.Context, a config.Account, q mirror.SyncRequest) (mirror.Run, error) {
	return mirrorCall(ctx, r, func(s *mirror.Store, b backend) (mirror.Run, error) {
		src, ok := b.(mirror.Source)
		if !ok {
			return mirror.Run{}, mirror.ErrInput
		}
		return s.Advance(ctx, src, a, q)
	})
}
func (r *sessionReader) SyncStatus(ctx context.Context, account, run string) (mirror.Run, error) {
	return mirrorCall(ctx, r, func(s *mirror.Store, _ backend) (mirror.Run, error) { return s.Status(ctx, account, run) })
}
func (r *sessionReader) SearchLocal(ctx context.Context, q mirror.Query) (mirror.Page, error) {
	return mirrorCall(ctx, r, func(s *mirror.Store, _ backend) (mirror.Page, error) { return s.Search(ctx, q) })
}
func (r *sessionReader) GetLocal(ctx context.Context, account, local string) (mirror.LocalMessage, error) {
	return mirrorCall(ctx, r, func(s *mirror.Store, _ backend) (mirror.LocalMessage, error) { return s.Get(ctx, account, local) })
}
func (r *sessionReader) AnnotateLocal(ctx context.Context, account, local, name, value string) (bool, error) {
	return mirrorCall(ctx, r, func(s *mirror.Store, _ backend) (bool, error) {
		e := s.Annotate(ctx, account, local, name, value)
		return e == nil, e
	})
}

func (r *sessionReader) AggregateLocal(ctx context.Context, q mirror.AggregateQuery) (mirror.AggregatePage, error) {
	return mirrorCall(ctx, r, func(s *mirror.Store, _ backend) (mirror.AggregatePage, error) { return s.Aggregate(ctx, q) })
}
