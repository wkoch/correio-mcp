package mcpserver

import (
	"context"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/mail"
)

type Undoer interface {
	UndoMoves(context.Context, config.Account, string) (mail.MovesResult, error)
}

type undoInput struct {
	AccountID   string `json:"account_id"`
	OperationID string `json:"operation_id"`
}

func addUndo(server *mcp.Server, gate chan struct{}, cfg config.Config, undoer Undoer, account func(string) (config.Account, error)) error {
	return register(server, gate, cfg.Limits, false, "undo_moves", "Reverse confirmed items of an explicitly authorized move operation once. Requires recorded destination identity, unchanged UIDVALIDITY in both folders, absent original UID and present destination UID without Deleted. Uncertain or unmapped items are refused. Uses scoped MOVE or checkpointed UIDPLUS; returns new references, never restores old UIDs. The returned operation_id identifies a separate durable undo record; repeating this request never repeats writes. Original history remains unchanged.", func(ctx context.Context, in undoInput) (mail.MovesResult, error) {
		a, err := account(in.AccountID)
		if err != nil {
			return mail.MovesResult{}, err
		}
		if mail.ValidateAccountID(in.OperationID) != nil {
			return mail.MovesResult{}, errInput
		}
		return undoer.UndoMoves(ctx, a, in.OperationID)
	})
}
