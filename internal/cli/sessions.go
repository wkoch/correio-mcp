package cli

import (
	"context"
	"reflect"

	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/imap"
	"github.com/wkoch/correio-mcp/internal/journal"
	"github.com/wkoch/correio-mcp/internal/mail"
	"github.com/wkoch/correio-mcp/internal/mcpserver"
)

type backend interface {
	mcpserver.Reader
	mcpserver.Writer
	mcpserver.Planner
	mcpserver.Mover
	mcpserver.Reconciler
	mcpserver.Undoer
}
type sessionReader struct {
	dir     string
	cfg     config.Config
	backend func(*journal.Store) backend
}

// Hold the process-wide file lock across intent, external effects, checkpoints
// and completion. Fresh loading under that lock prevents stale replay decisions.
// No background process or goroutine owns state after the handler returns.
func sessionCall[T any](ctx context.Context, r *sessionReader, call func(backend) (T, error)) (out T, err error) {
	state, err := waitState(ctx, r.dir)
	if err != nil {
		return out, err
	}
	defer func() {
		if closeErr := state.Close(); closeErr != nil {
			err = closeErr
		}
	}()
	cfg, err := state.Load()
	if err != nil {
		return out, err
	}
	if !reflect.DeepEqual(cfg, r.cfg) {
		return out, mcpserver.ErrConfigurationChanged
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	return call(r.backend(state.journal))
}

func (r *sessionReader) Inspect(ctx context.Context, a config.Account) (mail.AccountStatus, error) {
	return sessionCall(ctx, r, func(b backend) (mail.AccountStatus, error) { return b.Inspect(ctx, a) })
}

func (r *sessionReader) ListFolders(ctx context.Context, a config.Account, cursor string, limit int) (mail.FolderPage, error) {
	return sessionCall(ctx, r, func(b backend) (mail.FolderPage, error) { return b.ListFolders(ctx, a, cursor, limit) })
}

func (r *sessionReader) SearchMessages(ctx context.Context, a config.Account, query imap.SearchQuery) (mail.SearchPage, error) {
	return sessionCall(ctx, r, func(b backend) (mail.SearchPage, error) { return b.SearchMessages(ctx, a, query) })
}

func (r *sessionReader) GetMessage(ctx context.Context, a config.Account, ref mail.Reference, limit int) (mail.MessageContent, error) {
	return sessionCall(ctx, r, func(b backend) (mail.MessageContent, error) { return b.GetMessage(ctx, a, ref, limit) })
}

func (r *sessionReader) CreateFolder(ctx context.Context, a config.Account, folder, id string) (mail.FolderResult, error) {
	return sessionCall(ctx, r, func(b backend) (mail.FolderResult, error) { return b.CreateFolder(ctx, a, folder, id) })
}

func (r *sessionReader) SetFlags(ctx context.Context, a config.Account, change mail.FlagChange) (mail.FlagsResult, error) {
	return sessionCall(ctx, r, func(b backend) (mail.FlagsResult, error) { return b.SetFlags(ctx, a, change) })
}

func (r *sessionReader) PlanMoves(ctx context.Context, a config.Account, items []mail.MoveItem) (mail.MovePlan, error) {
	return sessionCall(ctx, r, func(b backend) (mail.MovePlan, error) { return b.PlanMoves(ctx, a, items) })
}

func (r *sessionReader) OperationStatus(ctx context.Context, a config.Account, id string) (mail.OperationStatus, error) {
	return sessionCall(ctx, r, func(b backend) (mail.OperationStatus, error) { return b.OperationStatus(ctx, a, id) })
}

func (r *sessionReader) ApplyMoves(ctx context.Context, a config.Account, id string) (mail.MovesResult, error) {
	return sessionCall(ctx, r, func(b backend) (mail.MovesResult, error) { return b.ApplyMoves(ctx, a, id) })
}

func (r *sessionReader) ReconcileMoves(ctx context.Context, a config.Account, id string) (mail.MoveReconciliation, error) {
	return sessionCall(ctx, r, func(b backend) (mail.MoveReconciliation, error) { return b.ReconcileMoves(ctx, a, id) })
}

func (r *sessionReader) UndoMoves(ctx context.Context, a config.Account, id string) (mail.MovesResult, error) {
	return sessionCall(ctx, r, func(b backend) (mail.MovesResult, error) { return b.UndoMoves(ctx, a, id) })
}
