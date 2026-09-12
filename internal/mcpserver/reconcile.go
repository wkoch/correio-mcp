package mcpserver

import (
	"context"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/mail"
)

type Reconciler interface {
	ReconcileMoves(context.Context, config.Account, string) (mail.MoveReconciliation, error)
}

func addReconciliation(server *mcp.Server, gate chan struct{}, cfg config.Config, reconciler Reconciler, account func(string) (config.Account, error)) error {
	return register(server, gate, cfg.Limits, true, "reconcile_moves", "Observe source and recorded destination identities of an executed move plan using read-only IMAP. Does not resume writes or change the historical journal result. Observations are not atomic; missing COPYUID or changed UIDVALIDITY stays unresolved. Never retry a copy based only on these observations.", func(ctx context.Context, in applyInput) (mail.MoveReconciliation, error) {
		a, err := account(in.AccountID)
		if err != nil {
			return mail.MoveReconciliation{}, err
		}
		if mail.ValidateAccountID(in.PlanID) != nil {
			return mail.MoveReconciliation{}, errInput
		}
		return reconciler.ReconcileMoves(ctx, a, in.PlanID)
	})
}
