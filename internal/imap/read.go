package imap

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	protocol "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/mail"
)

var ErrCursor = errors.New("invalid, expired or incompatible cursor")
var ErrRead = &mail.ReadFailure{Code: "read_failed", Message: "IMAP read failed", Retryable: true}
var ErrReadLimit = &mail.ReadFailure{Code: "read_limit", Message: "IMAP response exceeds read limit", Retryable: false}

type SearchQuery struct {
	Folder   string   `json:"folder"`
	Since    string   `json:"since,omitempty"`  // INTERNALDATE day, inclusive YYYY-MM-DD
	Before   string   `json:"before,omitempty"` // INTERNALDATE day, exclusive YYYY-MM-DD
	From     string   `json:"from,omitempty"`
	To       string   `json:"to,omitempty"`
	Subject  string   `json:"subject,omitempty"`
	Flags    []string `json:"flags,omitempty"`
	NotFlags []string `json:"not_flags,omitempty"`
	Cursor   string   `json:"cursor,omitempty"`
	Limit    int      `json:"limit,omitempty"`
}
type readCursor struct {
	Scope    string
	Snapshot string
	Validity uint32
	After    uint32
	High     uint32
}

func digest(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return fmt.Sprintf("%x", sum)
}
func (s *Inspector) encodeCursor(c readCursor) string {
	b, _ := json.Marshal(c)
	mac := hmac.New(sha256.New, s.cursorKey[:])
	mac.Write(b)
	return base64.RawURLEncoding.EncodeToString(append(mac.Sum(nil), b...))
}
func (s *Inspector) decodeCursor(token, scope string) (readCursor, error) {
	var c readCursor
	if len(token) > 2048 {
		return c, ErrCursor
	}
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(b) <= 32 {
		return c, ErrCursor
	}
	mac := hmac.New(sha256.New, s.cursorKey[:])
	mac.Write(b[32:])
	if !hmac.Equal(b[:32], mac.Sum(nil)) || json.Unmarshal(b[32:], &c) != nil || c.Scope != scope {
		return c, ErrCursor
	}
	return c, nil
}
func pageLimit(n int) (int, error) {
	if n == 0 {
		return 50, nil
	}
	if n < 1 || n > 200 {
		return 0, errors.New("page limit must be between 1 and 200")
	}
	return n, nil
}

func (s *Inspector) ListFolders(ctx context.Context, a config.Account, token string, limit int) (mail.FolderPage, error) {
	var out mail.FolderPage
	limit, err := pageLimit(limit)
	if err != nil {
		return out, err
	}
	scope := digest(struct {
		Account config.Account
		Kind    string
	}{a, "folders"})
	cur := readCursor{Scope: scope}
	if token != "" {
		cur, err = s.decodeCursor(token, scope)
		if err != nil {
			return out, err
		}
	}
	_, err = s.withSession(ctx, a, func(ctx context.Context, c *imapclient.Client) error {
		cmd := c.List("", "*", nil)
		defer cmd.Close()
		folders := make([]mail.Folder, 0)
		bytes := 0
		for f := cmd.Next(); f != nil; f = cmd.Next() {
			bytes += len(f.Mailbox)
			if len(folders) >= 10000 || bytes > 1<<20 {
				return ErrReadLimit
			}
			folder := mail.Folder{Name: f.Mailbox, Selectable: true, Attributes: []string{}}
			if f.Delim != 0 {
				folder.Delimiter = string(f.Delim)
			}
			for _, attr := range f.Attrs {
				bytes += len(attr)
				if bytes > 1<<20 {
					return ErrReadLimit
				}
				folder.Attributes = append(folder.Attributes, string(attr))
				if strings.EqualFold(string(attr), `\Noselect`) || strings.EqualFold(string(attr), `\NonExistent`) {
					folder.Selectable = false
				}
			}
			sort.Strings(folder.Attributes)
			folders = append(folders, folder)
		}
		if err := cmd.Close(); err != nil {
			return phaseError(ctx, err, ErrRead)
		}
		sort.Slice(folders, func(i, j int) bool { return folders[i].Name < folders[j].Name })
		snap := digest(folders)
		if token != "" && (cur.Snapshot != snap || uint64(cur.After) > uint64(len(folders))) {
			return ErrCursor
		}
		end := min(int(cur.After)+limit, len(folders))
		out = mail.FolderPage{Folders: folders[int(cur.After):end], Limit: limit}
		if end < len(folders) {
			cur.After = uint32(end)
			cur.Snapshot = snap
			out.NextCursor = s.encodeCursor(cur)
		}
		return nil
	})
	if err != nil {
		return mail.FolderPage{}, err
	}
	return out, nil
}

func searchCriteria(q SearchQuery) (*protocol.SearchCriteria, error) {
	bad := errors.New("invalid search query")
	if err := (mail.Reference{AccountID: "validation", Folder: q.Folder, UIDValidity: 1, UID: 1}).Validate(); err != nil {
		return nil, bad
	}
	criteria := &protocol.SearchCriteria{}
	for _, item := range []struct {
		raw    string
		target *time.Time
	}{{q.Since, &criteria.Since}, {q.Before, &criteria.Before}} {
		if item.raw != "" {
			d, e := time.Parse("2006-01-02", item.raw)
			if e != nil {
				return nil, bad
			}
			*item.target = d
		}
	}
	if !criteria.Since.IsZero() && !criteria.Before.IsZero() && !criteria.Since.Before(criteria.Before) {
		return nil, bad
	}
	for _, h := range []struct{ k, v string }{{"From", q.From}, {"To", q.To}, {"Subject", q.Subject}} {
		if len(h.v) > 1024 || !utf8.ValidString(h.v) || strings.ContainsFunc(h.v, unicode.IsControl) {
			return nil, bad
		}
		if h.v != "" {
			criteria.Header = append(criteria.Header, protocol.SearchCriteriaHeaderField{Key: h.k, Value: h.v})
		}
	}
	for i, flags := range [][]string{q.Flags, q.NotFlags} {
		if len(flags) > 6 {
			return nil, bad
		}
		for _, f := range flags {
			switch f {
			case `\Seen`, `\Answered`, `\Flagged`, `\Deleted`, `\Draft`, `\Recent`:
			default:
				return nil, bad
			}
			if i == 0 {
				criteria.Flag = append(criteria.Flag, protocol.Flag(f))
			} else {
				criteria.NotFlag = append(criteria.NotFlag, protocol.Flag(f))
			}
		}
	}
	return criteria, nil
}

func (s *Inspector) SearchMessages(ctx context.Context, a config.Account, q SearchQuery) (mail.SearchPage, error) {
	var out mail.SearchPage
	limit, err := pageLimit(q.Limit)
	if err != nil {
		return out, err
	}
	criteria, err := searchCriteria(q)
	if err != nil {
		return out, err
	}
	token := q.Cursor
	q.Cursor = ""
	q.Limit = 0
	scope := digest(struct {
		Account config.Account
		Query   SearchQuery
	}{a, q})
	cur := readCursor{Scope: scope}
	if token != "" {
		cur, err = s.decodeCursor(token, scope)
		if err != nil {
			return out, err
		}
	}
	_, err = s.withSession(ctx, a, func(ctx context.Context, c *imapclient.Client) error {
		box, err := c.Select(q.Folder, &protocol.SelectOptions{ReadOnly: true}).Wait()
		if err != nil {
			return phaseError(ctx, err, ErrRead)
		}
		if box.UIDValidity == 0 || box.UIDNext == 0 {
			return ErrProtocol
		}
		if token != "" {
			if cur.Validity != box.UIDValidity || cur.After > cur.High || cur.High >= uint32(box.UIDNext) {
				return ErrCursor
			}
		} else {
			cur.Validity = box.UIDValidity
			cur.High = uint32(box.UIDNext) - 1
		}
		uids := make([]protocol.UID, 0, limit+1)
		// Search fixed UID windows so even a large mailbox does not require expanding
		// an unbounded SEARCH result. The deadline also bounds sparse mailbox scans.
		for start := uint64(cur.After) + 1; start <= uint64(cur.High) && len(uids) <= limit; {
			end := min(start+4095, uint64(cur.High))
			criteria.UID = []protocol.UIDSet{{{Start: protocol.UID(start), Stop: protocol.UID(end)}}}
			data, e := c.UIDSearch(criteria, nil).Wait()
			if e != nil {
				return phaseError(ctx, e, ErrRead)
			}
			set, ok := data.All.(protocol.UIDSet)
			if !ok {
				return ErrProtocol
			}
			found := map[protocol.UID]bool{}
			for _, r := range set {
				if r.Start == 0 || r.Stop == 0 || r.Start > r.Stop || uint64(r.Start) < start || uint64(r.Stop) > end {
					return ErrProtocol
				}
				for n := uint64(r.Start); n <= uint64(r.Stop); n++ {
					found[protocol.UID(n)] = true
				}
			}
			window := make([]protocol.UID, 0, len(found))
			for uid := range found {
				window = append(window, uid)
			}
			sort.Slice(window, func(i, j int) bool { return window[i] < window[j] })
			uids = append(uids, window[:min(len(window), limit+1-len(uids))]...)
			start = end + 1
		}
		out = mail.SearchPage{Messages: []mail.MessageSummary{}, Limit: limit, DateBasis: "INTERNALDATE: day; since inclusive, before exclusive"}
		if len(uids) > limit {
			uids = uids[:limit]
			cur.After = uint32(uids[len(uids)-1])
			out.NextCursor = s.encodeCursor(cur)
		}
		if len(uids) == 0 {
			return nil
		}
		requested := map[protocol.UID]bool{}
		set := protocol.UIDSet{}
		for _, uid := range uids {
			set.AddNum(uid)
			requested[uid] = true
		}
		cmd := c.Fetch(set, &protocol.FetchOptions{UID: true, Envelope: true, Flags: true})
		defer cmd.Close()
		for msg := cmd.Next(); msg != nil; msg = cmd.Next() {
			b, e := msg.Collect()
			if e != nil {
				return phaseError(ctx, e, ErrRead)
			}
			if !requested[b.UID] {
				continue
			} // unsolicited flag updates are allowed
			if b.Envelope == nil {
				return ErrProtocol
			}
			delete(requested, b.UID)
			m := mail.MessageSummary{Reference: mail.Reference{AccountID: a.ID, Folder: q.Folder, UIDValidity: box.UIDValidity, UID: uint32(b.UID)}, Subject: b.Envelope.Subject, MessageID: b.Envelope.MessageID, Date: b.Envelope.Date, From: []string{}, To: []string{}, Flags: []string{}}
			for _, addr := range b.Envelope.From {
				m.From = append(m.From, addr.Addr())
			}
			for _, addr := range b.Envelope.Cc {
				m.Cc = append(m.Cc, addr.Addr())
			}
			for _, addr := range b.Envelope.To {
				m.To = append(m.To, addr.Addr())
			}
			for _, f := range b.Flags {
				m.Flags = append(m.Flags, string(f))
			}
			out.Messages = append(out.Messages, m)
		}
		if e := cmd.Close(); e != nil {
			return phaseError(ctx, e, ErrRead)
		}
		sort.Slice(out.Messages, func(i, j int) bool { return out.Messages[i].Reference.UID < out.Messages[j].Reference.UID })
		return nil
	})
	if err != nil {
		return mail.SearchPage{}, err
	}
	return out, nil
}

// Validate checks a search before a transport or credential store is accessed.
func (q SearchQuery) Validate() error {
	if _, err := pageLimit(q.Limit); err != nil {
		return err
	}
	if len(q.Cursor) > 2048 {
		return ErrCursor
	}
	_, err := searchCriteria(q)
	return err
}
