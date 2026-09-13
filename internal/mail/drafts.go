package mail

import "time"

type Address struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}
type AddressField struct {
	Addresses []Address `json:"addresses"`
	Status    string    `json:"status"`
}
type IDField struct {
	Values []string `json:"values"`
	Status string   `json:"status"`
}
type ReplyHeaders struct {
	From       AddressField `json:"from"`
	Sender     AddressField `json:"sender"`
	ReplyTo    AddressField `json:"reply_to"`
	To         AddressField `json:"to"`
	Cc         AddressField `json:"cc"`
	MessageID  IDField      `json:"message_id"`
	InReplyTo  IDField      `json:"in_reply_to"`
	References IDField      `json:"references"`
}
type MIMEPart struct {
	Part        string `json:"part"`
	MediaType   string `json:"media_type"`
	Disposition string `json:"disposition"`
	ContentID   string `json:"content_id,omitempty"`
	ParentType  string `json:"parent_type,omitempty"`
}
type DraftRequest struct {
	BodyLimit       int        `json:"-"`
	Original        Reference  `json:"original"`
	Mode            string     `json:"mode"`
	Body            string     `json:"body"`
	Sender          string     `json:"sender"`
	Folder          string     `json:"folder,omitempty"`
	To              *[]string  `json:"to,omitempty"`
	Cc              *[]string  `json:"cc,omitempty"`
	Subject         *string    `json:"subject,omitempty"`
	Quote           bool       `json:"quote,omitempty"`
	Attachments     []string   `json:"attachments,omitempty"`
	HTML            string     `json:"html,omitempty"`
	Previous        *Reference `json:"previous,omitempty"`
	ExpectedVersion string     `json:"expected_version,omitempty"`
}
type DraftSettings struct {
	Identities  []string `json:"identities"`
	Candidates  []string `json:"candidates"`
	Folder      string   `json:"folder"`
	UIDValidity uint32   `json:"uid_validity"`
	Blockers    []string `json:"blockers"`
}
type DraftPlan struct {
	Current         *DraftSnapshot `json:"current,omitempty"`
	PlanID          string         `json:"plan_id"`
	AccountID       string         `json:"account_id"`
	Folder          string         `json:"folder"`
	UIDValidity     uint32         `json:"uid_validity"`
	Sender          string         `json:"sender"`
	To              []string       `json:"to"`
	Cc              []string       `json:"cc"`
	Subject         string         `json:"subject"`
	Body            string         `json:"body"`
	Original        Reference      `json:"original"`
	InReplyTo       []string       `json:"in_reply_to"`
	References      []string       `json:"references"`
	MessageID       string         `json:"message_id"`
	ExpiresAt       time.Time      `json:"expires_at"`
	ContentHash     string         `json:"content_hash"`
	Warnings        []string       `json:"warnings"`
	Blockers        []string       `json:"blockers"`
	Previous        *Reference     `json:"previous,omitempty"`
	ExpectedVersion string         `json:"expected_version,omitempty"`
}
type DraftSnapshot struct {
	MediaType    string       `json:"media_type"`
	BodyComplete bool         `json:"body_complete"`
	Reference    Reference    `json:"reference"`
	Version      string       `json:"version"`
	ModSeq       uint64       `json:"modseq"`
	Flags        []string     `json:"flags"`
	Headers      ReplyHeaders `json:"headers"`
	Subject      string       `json:"subject"`
	Body         string       `json:"body"`
	IsDraft      bool         `json:"is_draft"`
	Untrusted    bool         `json:"untrusted"`
}
type DraftResult struct {
	PlanID     string         `json:"plan_id"`
	State      string         `json:"state"`
	Stage      string         `json:"stage"`
	Draft      *DraftSnapshot `json:"draft,omitempty"`
	Current    *DraftSnapshot `json:"current,omitempty"`
	Candidates []Reference    `json:"candidates,omitempty"`
	Limitation string         `json:"limitation,omitempty"`
}
