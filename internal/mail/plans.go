package mail

import (
	"strings"
	"time"
)

type MoveItem struct {
	Reference   Reference `json:"reference"`
	Destination string    `json:"destination"`
}
type MovePlan struct {
	PlanID    string     `json:"plan_id"`
	AccountID string     `json:"account_id"`
	Items     []MoveItem `json:"items"`
	ExpiresAt time.Time  `json:"expires_at"`
	Warnings  []string   `json:"warnings"`
}
type OperationStatus struct {
	OperationID string     `json:"operation_id"`
	AccountID   string     `json:"account_id"`
	Kind        string     `json:"kind"`
	State       string     `json:"state"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	ExpiresAt   time.Time  `json:"expires_at"`
	Expired     bool       `json:"expired"`
	ErrorCode   string     `json:"error_code,omitempty"`
	Result      any        `json:"result,omitempty"`
	DraftPlan   *DraftPlan `json:"draft_plan,omitempty"`
	Plan        *MovePlan  `json:"plan,omitempty"`
}

func ValidateMoves(account string, items []MoveItem) error {
	if len(items) == 0 || len(items) > 200 {
		return ErrInvalidWrite
	}
	seen := map[Reference]bool{}
	for _, item := range items {
		ref := item.Reference
		if ref.Validate() != nil || ref.AccountID != account || len(ref.Folder) > 1024 || seen[ref] {
			return ErrInvalidWrite
		}
		seen[ref] = true
		if ValidateFolderWrite(account, item.Destination, "plan") != nil || item.Destination == ref.Folder || (strings.EqualFold(ref.Folder, "INBOX") && strings.EqualFold(item.Destination, "INBOX")) {
			return ErrInvalidWrite
		}
	}
	return nil
}
