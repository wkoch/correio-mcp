package mcpserver

import (
	"context"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/imap"
	"github.com/wkoch/correio-mcp/internal/mail"
)

type Planner interface {
	PlanMoves(context.Context, config.Account, []mail.MoveItem) (mail.MovePlan, error)
	OperationStatus(context.Context, config.Account, string) (mail.OperationStatus, error)
}

var _ Planner = (*imap.Inspector)(nil)

type planInput struct {
	AccountID string          `json:"account_id"`
	Items     []mail.MoveItem `json:"items"`
}
type statusInput struct {
	AccountID   string `json:"account_id"`
	OperationID string `json:"operation_id,omitempty"`
	PlanID      string `json:"plan_id,omitempty"`
}

func addPlans(server *mcp.Server, gate chan struct{}, cfg config.Config, planner Planner, account func(string) (config.Account, error)) error {
	if err := register(server, gate, cfg.Limits, false, "plan_moves", "Persist an immutable move plan valid for 15 minutes. Does not move messages. At apply time, source identities, destinations and safe MOVE/UIDPLUS behavior must be verified. Review the returned plan and warnings before authorizing execution.", func(ctx context.Context, in planInput) (mail.MovePlan, error) {
		a, err := account(in.AccountID)
		if err != nil {
			return mail.MovePlan{}, err
		}
		if mail.ValidateMoves(in.AccountID, in.Items) != nil || len(in.Items) > cfg.Limits.MaxMoveMessages {
			return mail.MovePlan{}, errInput
		}
		return planner.PlanMoves(ctx, a, in.Items)
	}); err != nil {
		return err
	}
	return register(server, gate, cfg.Limits, true, "operation_status", "Read a durable operation or plan by operation_id or plan_id (exactly one). Historical results are not a live mailbox check. Uncertain operations require reconciliation and must not be blindly retried.", func(ctx context.Context, in statusInput) (mail.OperationStatus, error) {
		a, err := account(in.AccountID)
		if err != nil {
			return mail.OperationStatus{}, err
		}
		id := in.OperationID
		if id == "" {
			id = in.PlanID
		}
		if (in.OperationID == "") == (in.PlanID == "") || mail.ValidateAccountID(id) != nil {
			return mail.OperationStatus{}, errInput
		}
		return planner.OperationStatus(ctx, a, id)
	})
}
