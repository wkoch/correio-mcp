package mail

import "time"

type Folder struct {
	Name       string   `json:"name"`
	Delimiter  string   `json:"delimiter"`
	Attributes []string `json:"attributes"`
	Selectable bool     `json:"selectable"`
}
type FolderPage struct {
	Folders    []Folder `json:"folders"`
	NextCursor string   `json:"next_cursor,omitempty"`
	Limit      int      `json:"limit"`
}
type MessageSummary struct {
	Reference Reference `json:"reference"`
	Subject   string    `json:"subject"`
	MessageID string    `json:"message_id,omitempty"`
	From      []string  `json:"from"`
	To        []string  `json:"to"`
	Date      time.Time `json:"date"`
	Flags     []string  `json:"flags"`
}
type SearchPage struct {
	Messages   []MessageSummary `json:"messages"`
	NextCursor string           `json:"next_cursor,omitempty"`
	Limit      int              `json:"limit"`
	DateBasis  string           `json:"date_basis"`
}
