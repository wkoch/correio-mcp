package imap

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sort"

	protocol "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/mail"
	"github.com/wkoch/correio-mcp/internal/mirror"
)

type inventoryCursor struct {
	Account, Folder       string
	Validity, High, After uint32
}

// Inventory uses bounded UID windows, EXAMINE and PEEK. Persistent cursors are
// internal staging data, never accepted as authority for a remote write.
func (s *Inspector) Inventory(ctx context.Context, a config.Account, folder, token string, limit int) (mirror.InventoryPage, error) {
	out := mirror.InventoryPage{Messages: []mail.MessageSummary{}}
	if folder == "" || limit < 1 || limit > 200 || len(token) > 8192 {
		return out, ErrCursor
	}
	cur := inventoryCursor{Account: a.ID, Folder: folder}
	if token != "" {
		raw, e := base64.RawURLEncoding.DecodeString(token)
		if e != nil || json.Unmarshal(raw, &cur) != nil || cur.Account != a.ID || cur.Folder != folder || cur.Validity == 0 || cur.After > cur.High {
			return out, ErrCursor
		}
	}
	_, err := s.withSession(ctx, a, func(ctx context.Context, c *imapclient.Client) error {
		box, e := c.Select(folder, &protocol.SelectOptions{ReadOnly: true}).Wait()
		if e != nil {
			return phaseError(ctx, e, ErrRead)
		}
		if box.UIDValidity == 0 || box.UIDNext == 0 {
			return ErrProtocol
		}
		if token != "" {
			if cur.Validity != box.UIDValidity || cur.High >= uint32(box.UIDNext) {
				return errors.Join(ErrStaleReference, mirror.ErrIncomplete)
			}
		} else {
			cur.Validity = box.UIDValidity
			cur.High = uint32(box.UIDNext) - 1
		}
		out.Validity = cur.Validity
		var uids []protocol.UID
		// One window per page also bounds huge sparse mailboxes.
		end := min(uint64(cur.After)+4096, uint64(cur.High))
		if uint64(cur.After) < end {
			criteria := &protocol.SearchCriteria{UID: []protocol.UIDSet{{{Start: protocol.UID(cur.After + 1), Stop: protocol.UID(end)}}}}
			data, e := c.UIDSearch(criteria, nil).Wait()
			if e != nil {
				return phaseError(ctx, e, ErrRead)
			}
			set, ok := data.All.(protocol.UIDSet)
			if !ok {
				return ErrProtocol
			}
			seen := map[protocol.UID]bool{}
			for _, r := range set {
				if r.Start == 0 || r.Stop == 0 || r.Start > r.Stop || r.Start <= protocol.UID(cur.After) || uint64(r.Stop) > end {
					return ErrProtocol
				}
				for n := uint64(r.Start); n <= uint64(r.Stop); n++ {
					seen[protocol.UID(n)] = true
				}
			}
			for n := range seen {
				uids = append(uids, n)
			}
			sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
		}
		after := uint32(end)
		if len(uids) > limit {
			uids = uids[:limit]
			after = uint32(uids[len(uids)-1])
		}
		if len(uids) > 0 {
			set := protocol.UIDSetNum(uids...)
			cmd := c.Fetch(set, &protocol.FetchOptions{UID: true, Envelope: true, Flags: true, InternalDate: true})
			found := map[protocol.UID]bool{}
			for msg := cmd.Next(); msg != nil; msg = cmd.Next() {
				b, e := collectMetadata(c, msg)
				if e != nil {
					c.Close()
					return e
				}
				if !set.Contains(b.UID) {
					continue
				}
				if found[b.UID] || b.Envelope == nil {
					c.Close()
					return ErrProtocol
				}
				found[b.UID] = true
				env := b.Envelope
				m := mail.MessageSummary{Reference: mail.Reference{AccountID: a.ID, Folder: folder, UIDValidity: cur.Validity, UID: uint32(b.UID)}, Subject: env.Subject, MessageID: env.MessageID, Date: env.Date, InternalDate: b.InternalDate, Flags: []string{}}
				for _, addr := range env.From {
					m.From = append(m.From, addr.Addr())
				}
				for _, addr := range env.To {
					m.To = append(m.To, addr.Addr())
				}
				for _, addr := range env.Cc {
					m.Cc = append(m.Cc, addr.Addr())
				}
				for _, f := range b.Flags {
					m.Flags = append(m.Flags, string(f))
				}
				sort.Strings(m.Flags)
				out.Messages = append(out.Messages, m)
			}
			if e = cmd.Close(); e != nil {
				return phaseError(ctx, e, ErrRead)
			}
			if len(found) != len(uids) {
				return mirror.ErrIncomplete
			}
			for i := range out.Messages {
				m := &out.Messages[i]
				raw, e := fetchText(ctx, c, protocol.UID(m.Reference.UID), &protocol.FetchItemBodySection{Specifier: protocol.PartSpecifierHeader, Peek: true, HeaderFields: []string{"In-Reply-To", "References"}, Partial: &protocol.SectionPartial{Size: 32768}}, 32768)
				if e != nil {
					return e
				}
				h := parseReplyHeaders(raw, len(raw) >= 32768)
				if h.InReplyTo.Status == "valid" {
					m.InReplyTo = h.InReplyTo.Values
				}
				if h.References.Status == "valid" {
					m.References = h.References.Values
				}
			}
		}
		sort.Slice(out.Messages, func(i, j int) bool { return out.Messages[i].Reference.UID < out.Messages[j].Reference.UID })
		out.Complete = after >= cur.High
		cur.After = after
		if !out.Complete {
			raw, _ := json.Marshal(cur)
			out.Cursor = base64.RawURLEncoding.EncodeToString(raw)
		}
		return nil
	})
	return out, err
}

func (s *Inspector) ConfirmedMoves(account string) ([]mail.MovesResult, error) {
	if s.journal == nil {
		return []mail.MovesResult{}, nil
	}
	return s.journal.ConfirmedMoves(account)
}
