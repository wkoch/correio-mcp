package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/imap"
	"github.com/wkoch/correio-mcp/internal/mail"
)

type Writer interface {
	CreateFolder(context.Context, config.Account, string, string) (mail.FolderResult, error)
	SetFlags(context.Context, config.Account, mail.FlagChange) (mail.FlagsResult, error)
}

var _ Writer = (*imap.Inspector)(nil)

type createInput struct {
	AccountID   string `json:"account_id"`
	Folder      string `json:"folder"`
	OperationID string `json:"operation_id"`
}
type flagsInput struct {
	AccountID string `json:"account_id"`
	mail.FlagChange
}

func addWrites(server *mcp.Server, gate chan struct{}, cfg config.Config, writer Writer, account func(string) (config.Account, error)) error {
	if err := register(server, gate, cfg.Limits, false, "create_folder", "Create a folder after explicit user instruction, or report that it already exists. Reuse operation_id only for identical arguments. A private durable journal is required; uncertain results must be reconciled, not blindly retried.", func(ctx context.Context, in createInput) (mail.FolderResult, error) {
		a, err := account(in.AccountID)
		if err != nil {
			return mail.FolderResult{}, err
		}
		if err := mail.ValidateFolderWrite(in.AccountID, in.Folder, in.OperationID); err != nil {
			return mail.FolderResult{}, errInput
		}
		return writer.CreateFolder(ctx, a, in.Folder, in.OperationID)
	}); err != nil {
		return err
	}
	return register(server, gate, cfg.Limits, false, "set_flags", "Add or remove Seen, Answered, Flagged or Draft after explicit user instruction. Deleted, Recent and custom flags cannot be changed. References must include account/folder/UIDVALIDITY/UID. Inspect every item status; uncertain means a write may have occurred. operation_id replay protection is durable; interrupted operations require reconciliation.", func(ctx context.Context, in flagsInput) (mail.FlagsResult, error) {
		a, err := account(in.AccountID)
		if err != nil {
			return mail.FlagsResult{}, err
		}
		if err := in.FlagChange.Validate(in.AccountID); err != nil || len(in.References) > cfg.Limits.MaxMoveMessages {
			return mail.FlagsResult{}, errInput
		}
		return writer.SetFlags(ctx, a, in.FlagChange)
	})
}
