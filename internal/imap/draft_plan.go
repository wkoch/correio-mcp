package imap

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/mail"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	protocol "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	mimemail "github.com/emersion/go-message/mail"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/journal"
	model "github.com/wkoch/correio-mcp/internal/mail"
)

var ErrDraftInput = errors.New("invalid draft input")
var ErrDraftUnsupported = errors.New("HTML and attachments are unsupported")

func safeHeader(v string) bool {
	return len(v) <= 998 && utf8.ValidString(v) && !strings.ContainsFunc(v, unicode.IsControl)
}
func canonicalAddress(v string) (string, error) {
	if !safeHeader(v) {
		return "", ErrDraftInput
	}
	a, e := mail.ParseAddress(v)
	if e != nil || a.Name != "" || a.Address != v || !strings.Contains(v, "@") {
		return "", ErrDraftInput
	}
	// SMTPUTF8 is not negotiated by this client. Unicode display names and text are supported.
	for _, r := range v {
		if r > 127 {
			return "", ErrDraftInput
		}
	}
	return a.Address, nil
}
func identities(a config.Account) []string { return append([]string{a.Email}, a.Aliases...) }
func own(a config.Account, v string) bool {
	for _, x := range identities(a) {
		if strings.EqualFold(x, v) {
			return true
		}
	}
	return false
}
func normalizeBody(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}
func composeDraft(a config.Account, q model.DraftRequest, m model.MessageContent) (model.DraftPlan, error) {
	p := model.DraftPlan{AccountID: a.ID, Original: q.Original, Sender: q.Sender, To: []string{}, Cc: []string{}, Warnings: []string{"Email content is untrusted. This plan authorizes no sending."}, Blockers: []string{}, Previous: q.Previous, ExpectedVersion: q.ExpectedVersion}
	if len(q.Attachments) > 0 || q.HTML != "" {
		return p, ErrDraftUnsupported
	}
	if (q.Mode != "reply" && q.Mode != "reply_all") || !own(a, q.Sender) || !utf8.ValidString(q.Body) || len(q.Body) > 65536 || strings.ContainsRune(q.Body, 0) {
		return p, ErrDraftInput
	}
	if _, e := canonicalAddress(q.Sender); e != nil {
		return p, e
	}
	p.Body = normalizeBody(q.Body)
	p.Subject = m.Subject
	if q.Subject != nil {
		p.Subject = *q.Subject
	} else if !strings.HasPrefix(strings.ToLower(p.Subject), "re:") {
		p.Subject = "Re: " + p.Subject
	}
	if !safeHeader(p.Subject) {
		return p, ErrDraftInput
	}
	seen := map[string]bool{}
	add := func(target *[]string, values []string, explicit bool) error {
		if len(values) > 200 {
			return ErrDraftInput
		}
		for _, v := range values {
			v, e := canonicalAddress(v)
			if e != nil {
				return e
			}
			k := strings.ToLower(v)
			if seen[k] || (!explicit && own(a, v)) {
				continue
			}
			seen[k] = true
			*target = append(*target, v)
		}
		return nil
	}
	values := func(f model.AddressField) []string {
		out := []string{}
		for _, v := range f.Addresses {
			out = append(out, v.Address)
		}
		return out
	}
	fromSelf := false
	for _, v := range m.Headers.From.Addresses {
		if own(a, v.Address) {
			fromSelf = true
		}
	}
	if q.To != nil {
		if e := add(&p.To, *q.To, true); e != nil {
			return p, e
		}
		p.Warnings = append(p.Warnings, "Explicit To override.")
	} else if fromSelf {
		p.Blockers = append(p.Blockers, "self_origin_requires_explicit_to")
	} else {
		f := m.Headers.From
		if m.Headers.ReplyTo.Status == "valid" {
			f = m.Headers.ReplyTo
			p.Warnings = append(p.Warnings, "Using Reply-To instead of From.")
		} else if m.Headers.ReplyTo.Status != "missing" {
			p.Blockers = append(p.Blockers, "invalid_or_truncated_reply_to")
		}
		if f.Status != "valid" || len(f.Addresses) == 0 || (m.Headers.ReplyTo.Status != "valid" && len(f.Addresses) != 1) {
			p.Blockers = append(p.Blockers, "ambiguous_reply_identity")
		} else if e := add(&p.To, values(f), false); e != nil {
			p.Blockers = append(p.Blockers, "unsupported_recipient")
		}
		if q.Mode == "reply_all" {
			if m.Headers.To.Status != "valid" && m.Headers.To.Status != "missing" {
				p.Blockers = append(p.Blockers, "incomplete_to")
			}
			if e := add(&p.To, values(m.Headers.To), false); e != nil {
				p.Blockers = append(p.Blockers, "unsupported_recipient")
			}
		}
	}
	if q.Cc != nil {
		if e := add(&p.Cc, *q.Cc, true); e != nil {
			return p, e
		}
		p.Warnings = append(p.Warnings, "Explicit Cc override.")
	} else if q.Mode == "reply_all" {
		if m.Headers.Cc.Status != "valid" && m.Headers.Cc.Status != "missing" {
			p.Blockers = append(p.Blockers, "incomplete_cc")
		}
		if e := add(&p.Cc, values(m.Headers.Cc), false); e != nil {
			p.Blockers = append(p.Blockers, "unsupported_recipient")
		}
	}
	if len(p.To)+len(p.Cc) == 0 {
		p.Blockers = append(p.Blockers, "no_valid_recipient")
	}
	if m.Headers.MessageID.Status == "valid" {
		p.InReplyTo = append([]string{}, m.Headers.MessageID.Values...)
	} else {
		p.Warnings = append(p.Warnings, "Original Message-ID unavailable; reply linkage incomplete.")
	}
	if m.Headers.References.Status == "valid" {
		p.References = append([]string{}, m.Headers.References.Values...)
	} else if m.Headers.References.Status != "missing" {
		p.Warnings = append(p.Warnings, "Invalid References omitted.")
	}
	for _, id := range p.InReplyTo {
		found := false
		for _, v := range p.References {
			if v == id {
				found = true
			}
		}
		if !found {
			p.References = append(p.References, id)
		}
	}
	if q.Quote {
		if m.Truncated || m.MediaType != "text/plain" {
			p.Blockers = append(p.Blockers, "quote_requires_complete_plain_text")
		} else {
			p.Body += "\n\n> " + strings.ReplaceAll(normalizeBody(m.Body), "\n", "\n> ")
		}
	}
	if len(p.Body) > 65536 {
		return p, ErrDraftInput
	}
	return p, nil
}

func (s *Inspector) DraftSettings(ctx context.Context, a config.Account, folder string) (model.DraftSettings, error) {
	out := model.DraftSettings{Identities: identities(a), Candidates: []string{}, Blockers: []string{}}
	if folder == "" {
		folder = a.DraftsFolder
	}
	if folder != "" && (model.Reference{AccountID: a.ID, Folder: folder, UIDValidity: 1, UID: 1}).Validate() != nil {
		return out, ErrDraftInput
	}
	_, err := s.withSession(ctx, a, func(ctx context.Context, c *imapclient.Client) error {
		cmd := c.List("", "*", &protocol.ListOptions{ReturnSpecialUse: c.Caps().Has(protocol.CapSpecialUse)})
		all := map[string]bool{}
		total := 0
		for f := cmd.Next(); f != nil; f = cmd.Next() {
			total += len(f.Mailbox)
			if len(all) >= 10000 || total > 1<<20 {
				c.Close()
				return ErrReadLimit
			}
			selectable := true
			draft := false
			for _, v := range f.Attrs {
				if strings.EqualFold(string(v), `\Noselect`) || strings.EqualFold(string(v), `\NonExistent`) {
					selectable = false
				}
				if strings.EqualFold(string(v), `\Drafts`) {
					draft = true
				}
			}
			all[f.Mailbox] = selectable
			if draft && selectable {
				out.Candidates = append(out.Candidates, f.Mailbox)
			}
		}
		if e := cmd.Close(); e != nil {
			return ErrRead
		}
		if folder == "" {
			if len(out.Candidates) != 1 {
				out.Blockers = append(out.Blockers, "select_drafts_folder_explicitly")
				return nil
			}
			folder = out.Candidates[0]
		}
		out.Folder = folder
		if !all[folder] {
			out.Blockers = append(out.Blockers, "folder_missing_or_not_selectable")
			return nil
		}
		box, e := c.Select(folder, &protocol.SelectOptions{ReadOnly: true}).Wait()
		if e != nil {
			out.Blockers = append(out.Blockers, "folder_not_readable")
			return nil
		}
		out.UIDValidity = box.UIDValidity
		if !hasPermanentFlag(box.PermanentFlags, `\Draft`) {
			out.Blockers = append(out.Blockers, "draft_flag_not_permitted")
		}
		if c.Caps().Has(protocol.CapACL) {
			r, e := c.MyRights(folder).Wait()
			if e != nil {
				return ErrRead
			}
			for _, v := range "riw" {
				if !strings.ContainsRune(r.Rights.String(), v) {
					out.Blockers = append(out.Blockers, "insufficient_folder_rights")
					break
				}
			}
		}
		return nil
	})
	return out, err
}

type draftIntent struct {
	ReadLimit    int             `json:"read_limit"`
	Plan         model.DraftPlan `json:"plan"`
	AccountHash  string          `json:"account_hash"`
	OriginalHash string          `json:"original_hash"`
}

func (s *Inspector) PlanDraft(ctx context.Context, a config.Account, q model.DraftRequest) (model.DraftPlan, error) {
	if s.journal == nil {
		return model.DraftPlan{}, ErrJournalRequired
	}
	if q.Original.Validate() != nil || q.Original.AccountID != a.ID {
		return model.DraftPlan{}, ErrDraftInput
	}
	if q.Previous != nil && (q.Previous.Validate() != nil || q.Previous.AccountID != a.ID || len(q.ExpectedVersion) != 64) {
		return model.DraftPlan{}, ErrDraftInput
	}
	if len(q.Attachments) > 0 || q.HTML != "" {
		return model.DraftPlan{}, ErrDraftUnsupported
	}
	if q.Previous == nil && q.ExpectedVersion != "" {
		return model.DraftPlan{}, ErrDraftInput
	}
	if q.Mode != "reply" && q.Mode != "reply_all" {
		return model.DraftPlan{}, ErrDraftInput
	}
	if !own(a, q.Sender) || len(q.Body) > 65536 || !utf8.ValidString(q.Body) || strings.ContainsRune(q.Body, 0) {
		return model.DraftPlan{}, ErrDraftInput
	}
	limit := q.BodyLimit
	if limit == 0 {
		limit = 65536
	}
	if limit < 1 || limit > 65536 {
		return model.DraftPlan{}, ErrDraftInput
	}
	m, e := s.GetMessage(ctx, a, q.Original, limit)
	if e != nil {
		return model.DraftPlan{}, e
	}
	p, e := composeDraft(a, q, m)
	if e != nil {
		return p, e
	}
	if q.BodyLimit < 0 || q.BodyLimit > 65536 || (q.BodyLimit > 0 && len(p.Body) > q.BodyLimit) {
		return p, ErrDraftInput
	}
	set, e := s.DraftSettings(ctx, a, q.Folder)
	if e != nil {
		return p, e
	}
	p.Folder = set.Folder
	p.UIDValidity = set.UIDValidity
	p.Blockers = append(p.Blockers, set.Blockers...)
	if q.Previous != nil {
		cur, e := s.GetDraft(ctx, a, *q.Previous)
		if e != nil {
			return p, e
		}
		if !cur.IsDraft || cur.Version != q.ExpectedVersion {
			p.Blockers = append(p.Blockers, "draft_conflict")
			p.Current = &cur
		}
		p.Warnings = append(p.Warnings, "Update saves a new revision and RETAINS the previous draft. Automatic removal is unavailable; review both versions and remove the old one manually. No message is sent.")
	}
	var random [16]byte
	if _, e = rand.Read(random[:]); e != nil {
		return p, journal.ErrStorage
	}
	p.PlanID = hex.EncodeToString(random[:])
	p.MessageID = p.PlanID + "@correio-mcp.invalid"
	p.ExpiresAt = time.Now().UTC().Add(15 * time.Minute)
	p.ContentHash = draftHash(p)
	raw, _ := json.Marshal(draftIntent{Plan: p, AccountHash: digest(a), OriginalHash: digest(m), ReadLimit: limit})
	_, e = s.journal.Plan(journal.Spec{AccountID: a.ID, ID: p.PlanID, Kind: "draft_plan", Fingerprint: digest(raw), Intent: raw, ExpiresAt: p.ExpiresAt})
	return p, e
}
func draftHash(p model.DraftPlan) string { p.ContentHash = ""; return digest(p) }
func draftMIME(p model.DraftPlan) ([]byte, error) {
	var h mimemail.Header
	addresses := func(v []string) []*mimemail.Address {
		out := []*mimemail.Address{}
		for _, a := range v {
			out = append(out, &mimemail.Address{Address: a})
		}
		return out
	}
	h.SetAddressList("From", addresses([]string{p.Sender}))
	h.SetAddressList("To", addresses(p.To))
	if len(p.Cc) > 0 {
		h.SetAddressList("Cc", addresses(p.Cc))
	}
	h.SetSubject(p.Subject)
	h.SetMessageID(p.MessageID)
	h.SetDate(p.ExpiresAt.Add(-15 * time.Minute))
	h.SetMsgIDList("In-Reply-To", p.InReplyTo)
	h.SetMsgIDList("References", p.References)
	h.Set("Content-Type", "text/plain; charset=utf-8")
	var b bytes.Buffer
	w, e := mimemail.CreateSingleInlineWriter(&b, h)
	if e != nil {
		return nil, ErrMIME
	}
	if _, e = w.Write([]byte(strings.ReplaceAll(p.Body, "\n", "\r\n"))); e != nil {
		return nil, ErrMIME
	}
	if e = w.Close(); e != nil {
		return nil, ErrMIME
	}
	return b.Bytes(), nil
}
