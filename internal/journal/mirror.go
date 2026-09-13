package journal

import (
	"encoding/json"
	"github.com/wkoch/correio-mcp/internal/mail"
)

// ConfirmedMoves exports only already verified operation evidence. It never
// changes records or treats an uncertain operation as completed.
func (s *Store) ConfirmedMoves(account string) ([]mail.MovesResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.poisoned {
		return nil, ErrStorage
	}
	out := []mail.MovesResult{}
	for _, r := range s.records {
		if r.AccountID != account || (r.Kind != "move_plan" && r.Kind != "undo_moves") {
			continue
		}
		var result mail.MovesResult
		if len(r.Result) == 0 {
			continue
		}
		if json.Unmarshal(r.Result, &result) != nil {
			return nil, ErrStorage
		}
		confirmed := mail.MovesResult{OperationID: r.ID, Items: []mail.MoveResult{}}
		for _, item := range result.Items {
			if item.Status == "succeeded" && item.Destination != nil && item.Reference.AccountID == account && item.Destination.AccountID == account {
				confirmed.Items = append(confirmed.Items, item)
			}
		}
		if len(confirmed.Items) > 0 {
			out = append(out, confirmed)
		}
	}
	return out, nil
}
