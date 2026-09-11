package mail

import "errors"

var ErrInvalidWrite = errors.New("invalid write arguments")

type FolderResult struct {
	OperationID string `json:"operation_id"`
	AccountID   string `json:"account_id"`
	Folder      string `json:"folder"`
	Status      string `json:"status"`
	Code        string `json:"code,omitempty"`
}
type FlagChange struct {
	OperationID string      `json:"operation_id"`
	References  []Reference `json:"references"`
	Add         []string    `json:"add,omitempty"`
	Remove      []string    `json:"remove,omitempty"`
}
type FlagResult struct {
	Reference Reference `json:"reference"`
	Status    string    `json:"status"`
	Code      string    `json:"code,omitempty"`
	Flags     []string  `json:"flags"`
}
type FlagsResult struct {
	OperationID string       `json:"operation_id"`
	Items       []FlagResult `json:"items"`
}

func (q FlagChange) Validate(accountID string) error {
	if ValidateAccountID(q.OperationID) != nil || len(q.References) == 0 || len(q.References) > 200 || len(q.Add)+len(q.Remove) == 0 {
		return ErrInvalidWrite
	}
	seen := map[Reference]bool{}
	for _, ref := range q.References {
		if ref.Validate() != nil || ref.AccountID != accountID || len(ref.Folder) > 1024 || seen[ref] {
			return ErrInvalidWrite
		}
		seen[ref] = true
	}
	flags := map[string]bool{}
	for _, group := range [][]string{q.Add, q.Remove} {
		for _, f := range group {
			if flags[f] || (f != "\\Seen" && f != "\\Answered" && f != "\\Flagged" && f != "\\Draft") {
				return ErrInvalidWrite
			}
			flags[f] = true
		}
	}
	return nil
}
func ValidateFolderWrite(accountID, folder, operationID string) error {
	if ValidateAccountID(operationID) != nil || len(folder) > 1024 || (Reference{AccountID: accountID, Folder: folder, UIDValidity: 1, UID: 1}).Validate() != nil {
		return ErrInvalidWrite
	}
	return nil
}
