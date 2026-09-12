package mail

type MoveResult struct {
	Reference   Reference  `json:"reference"`
	Destination *Reference `json:"destination,omitempty"`
	Status      string     `json:"status"`
	Code        string     `json:"code,omitempty"`
}

type MovesResult struct {
	OperationID string       `json:"operation_id"`
	Items       []MoveResult `json:"items"`
}
