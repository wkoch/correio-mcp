package imap

import (
	"context"
	"errors"
	"io"

	protocol "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/mail"
)

var (
	ErrStaleReference  = &mail.ReadFailure{Code: "stale_reference", Message: "message UIDVALIDITY has changed", Retryable: false}
	ErrMessageNotFound = &mail.ReadFailure{Code: "message_not_found", Message: "message no longer exists", Retryable: false}
)

// GetMessage retrieves one textual presentation. HTML is returned as untrusted data.
func (s *Inspector) GetMessage(ctx context.Context, a config.Account, ref mail.Reference, limit int) (mail.MessageContent, error) {
	if err := ref.Validate(); err != nil {
		return mail.MessageContent{}, err
	}
	if ref.AccountID != a.ID {
		return mail.MessageContent{}, errors.New("message account mismatch")
	}
	if limit == 0 {
		limit = 64 << 10
	}
	if limit < 1 || limit > 64<<10 {
		return mail.MessageContent{}, errors.New("body limit must be between 1 and 65536")
	}
	var out mail.MessageContent
	_, err := s.withSession(ctx, a, func(ctx context.Context, c *imapclient.Client) error {
		box, err := c.Select(ref.Folder, &protocol.SelectOptions{ReadOnly: true}).Wait()
		if err != nil {
			return phaseError(ctx, err, ErrRead)
		}
		if box.UIDValidity != ref.UIDValidity {
			return ErrStaleReference
		}
		cmd := c.Fetch(protocol.UIDSetNum(protocol.UID(ref.UID)), &protocol.FetchOptions{UID: true, Envelope: true, Flags: true, InternalDate: true, BodyStructure: &protocol.FetchItemBodyStructure{Extended: true}})
		var meta *imapclient.FetchMessageBuffer
		for msg := cmd.Next(); msg != nil; msg = cmd.Next() {
			b, e := collectMetadata(c, msg)
			if e != nil {
				c.Close()
				return phaseError(ctx, e, ErrRead)
			}
			if uint32(b.UID) == ref.UID {
				if meta != nil {
					c.Close()
					return ErrProtocol
				}
				meta = b
			}
		}
		if err := cmd.Close(); err != nil {
			return phaseError(ctx, err, ErrRead)
		}
		if meta == nil {
			return ErrMessageNotFound
		}
		if meta.Envelope == nil {
			return ErrProtocol
		}
		selected, attachments, err := contentStructure(meta.BodyStructure)
		if err != nil {
			return err
		}
		env := meta.Envelope
		out = mail.MessageContent{MessageSummary: mail.MessageSummary{Reference: ref, Subject: env.Subject, MessageID: env.MessageID, Date: env.Date, InternalDate: meta.InternalDate, From: []string{}, To: []string{}, Flags: []string{}}, BodyLimit: limit, Untrusted: true, Attachments: attachments}
		for _, v := range env.From {
			out.From = append(out.From, v.Addr())
		}
		for _, v := range env.To {
			out.To = append(out.To, v.Addr())
		}
		for _, v := range env.Cc {
			out.Cc = append(out.Cc, v.Addr())
		}
		rawHeaders, e := fetchText(ctx, c, protocol.UID(ref.UID), &protocol.FetchItemBodySection{Specifier: protocol.PartSpecifierHeader, Peek: true, Partial: &protocol.SectionPartial{Size: 32768}}, 32768)
		if e != nil {
			return e
		}
		out.Headers = parseReplyHeaders(rawHeaders, len(rawHeaders) >= 32768)
		out.Parts = mimeParts(meta.BodyStructure)
		for _, v := range meta.Flags {
			out.Flags = append(out.Flags, string(v))
		}
		if selected == nil {
			return nil
		}
		// Allow transfer encoding overhead while placing an independent bound on network bytes.
		wireLimit := int64(4*(limit+1) + 1024)
		section := &protocol.FetchItemBodySection{Part: selected.path, Peek: true, Partial: &protocol.SectionPartial{Size: wireLimit}}
		raw, err := fetchText(ctx, c, protocol.UID(ref.UID), section, wireLimit)
		if err != nil {
			return err
		}
		sourceTruncated := int64(selected.body.Size) > int64(len(raw)) || int64(len(raw)) == wireLimit
		out.MediaType = selected.body.MediaType()
		out.Body, out.Truncated, err = decodeText(raw, selected.body.Params["charset"], selected.body.Encoding, limit, sourceTruncated)
		return err
	})
	if err != nil {
		return mail.MessageContent{}, err
	}
	return out, nil
}

// Stream literals instead of Collect, which would allocate the entire server literal.
func fetchText(ctx context.Context, c *imapclient.Client, uid protocol.UID, section *protocol.FetchItemBodySection, limit int64) ([]byte, error) {
	cmd := c.Fetch(protocol.UIDSetNum(uid), &protocol.FetchOptions{UID: true, BodySection: []*protocol.FetchItemBodySection{section}})
	var result []byte
	found := false
	for msg := cmd.Next(); msg != nil; msg = cmd.Next() {
		var gotUID protocol.UID
		var body []byte
		hasBody := false
		for item := msg.Next(); item != nil; item = msg.Next() {
			switch v := item.(type) {
			case imapclient.FetchItemDataUID:
				gotUID = v.UID
			case imapclient.FetchItemDataBodySection:
				if v.Literal == nil || !v.MatchCommand(section) || hasBody {
					abortLiteral(c, v.Literal)
					return nil, ErrProtocol
				}
				if v.Literal.Size() > limit {
					abortLiteral(c, v.Literal)
					return nil, ErrReadLimit
				}
				var err error
				body, err = io.ReadAll(io.LimitReader(v.Literal, limit+1))
				if err != nil {
					c.Close()
					return nil, phaseError(ctx, err, ErrRead)
				}
				if int64(len(body)) > limit {
					c.Close()
					return nil, ErrReadLimit
				}
				hasBody = true
			}
		}
		if gotUID == uid && hasBody {
			if found {
				c.Close()
				return nil, ErrProtocol
			}
			result = body
			found = true
		}
	}
	if err := cmd.Close(); err != nil {
		return nil, phaseError(ctx, err, ErrRead)
	}
	if !found {
		return nil, ErrRead
	}
	return result, nil
}

// Closing the socket unblocks reads, but Client.Close also joins the decoder.
// Release its literal handoff concurrently so neither side waits on the other.
func abortLiteral(c *imapclient.Client, literal io.Reader) {
	done := make(chan struct{})
	go func() { c.Close(); close(done) }()
	if literal != nil {
		io.Copy(io.Discard, literal)
	}
	<-done
}

func collectMetadata(c *imapclient.Client, msg *imapclient.FetchMessageData) (*imapclient.FetchMessageBuffer, error) {
	b := new(imapclient.FetchMessageBuffer)
	for item := msg.Next(); item != nil; item = msg.Next() {
		switch v := item.(type) {
		case imapclient.FetchItemDataInternalDate:
			b.InternalDate = v.Time
		case imapclient.FetchItemDataModSeq:
			b.ModSeq = v.ModSeq
		case imapclient.FetchItemDataUID:
			b.UID = v.UID
		case imapclient.FetchItemDataEnvelope:
			b.Envelope = v.Envelope
		case imapclient.FetchItemDataFlags:
			b.Flags = v.Flags
		case imapclient.FetchItemDataBodyStructure:
			b.BodyStructure = v.BodyStructure
		case imapclient.FetchItemDataBodySection:
			abortLiteral(c, v.Literal)
			return nil, ErrProtocol
		case imapclient.FetchItemDataBinarySection:
			abortLiteral(c, v.Literal)
			return nil, ErrProtocol
		}
	}
	return b, nil
}
