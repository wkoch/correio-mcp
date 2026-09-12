package mail

import "time"

type ReferenceObservation struct {
	State   string `json:"state"`
	Deleted bool   `json:"deleted"`
}
type MoveObservation struct {
	Reference   Reference            `json:"reference"`
	Destination *Reference           `json:"destination,omitempty"`
	Source      ReferenceObservation `json:"source"`
	Target      ReferenceObservation `json:"target"`
	State       string               `json:"state"`
}
type MoveReconciliation struct {
	OperationID string            `json:"operation_id"`
	CheckedAt   time.Time         `json:"checked_at"`
	Items       []MoveObservation `json:"items"`
}
