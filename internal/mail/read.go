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
	Reference    Reference `json:"reference"`
	Subject      string    `json:"subject"`
	MessageID    string    `json:"message_id,omitempty"`
	From         []string  `json:"from"`
	To           []string  `json:"to"`
	Cc           []string  `json:"cc"`
	Date         time.Time `json:"date"`
	InternalDate time.Time `json:"internal_date"`
	InReplyTo    []string  `json:"in_reply_to"`
	References   []string  `json:"references"`
	Flags        []string  `json:"flags"`
}
type SearchPage struct {
	Messages   []MessageSummary `json:"messages"`
	NextCursor string           `json:"next_cursor,omitempty"`
	Limit      int              `json:"limit"`
	DateBasis  string           `json:"date_basis"`
}

// Attachment describes server MIME metadata; no attachment bytes are downloaded.
type Attachment struct {
	Part         string `json:"part"`
	Filename     string `json:"filename"`
	MediaType    string `json:"media_type"`
	EncodedBytes int64  `json:"encoded_bytes"`
	ContentID    string `json:"content_id,omitempty"`
}

type MessageContent struct {
	Headers ReplyHeaders `json:"headers"`
	Parts   []MIMEPart   `json:"parts"`
	MessageSummary
	Body        string       `json:"body"`
	MediaType   string       `json:"media_type"`
	BodyLimit   int          `json:"body_limit"`
	Truncated   bool         `json:"truncated"`
	Untrusted   bool         `json:"untrusted"`
	Attachments []Attachment `json:"attachments"`
}
