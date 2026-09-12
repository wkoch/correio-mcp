package mcpserver

import (
	"context"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/mail"
)

type Mover interface {
	ApplyMoves(context.Context, config.Account, string) (mail.MovesResult, error)
}

type applyInput struct {
	AccountID string `json:"account_id"`
	PlanID    string `json:"plan_id"`
}

func addMoves(server *mcp.Server, gate chan struct{}, cfg config.Config, mover Mover, account func(string) (config.Account, error)) error {
	return register(server, gate, cfg.Limits, false, "apply_moves", "Execute a reviewed, explicitly authorized persisted plan using native UID MOVE or a checkpointed UIDPLUS fallback. Requires explicitly advertised MOVE or UIDPLUS; fallback verifies and persists COPYUID before removing the source with scoped UID EXPUNGE. Returns durable per-item outcomes; repeating a plan never repeats writes. Uncertain results require reconciliation. A destination reference is only returned from validated COPYUID mapping.", func(ctx context.Context, in applyInput) (mail.MovesResult, error) {
		a, err := account(in.AccountID)
		if err != nil {
			return mail.MovesResult{}, err
		}
		if mail.ValidateAccountID(in.PlanID) != nil {
			return mail.MovesResult{}, errInput
		}
		return mover.ApplyMoves(ctx, a, in.PlanID)
	})
}
