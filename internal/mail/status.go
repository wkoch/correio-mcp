package mail

// AccountStatus is a point-in-time authenticated probe, not a live connection.
// Advertised extensions do not prove that safe move/undo is available: later
// write stages must verify their actual behavior and destination references.
type AccountStatus struct {
	AccountID         string   `json:"account_id"`
	Connected         bool     `json:"connected"`
	TLSVersion        string   `json:"tls_version"`
	Capabilities      []string `json:"capabilities"`
	UIDMoveAdvertised bool     `json:"uid_move_advertised"`
	UIDPlusAdvertised bool     `json:"uid_plus_advertised"`
}
