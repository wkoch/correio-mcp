package imap

import (
	"bytes"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	protocol "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset"
	"github.com/wkoch/correio-mcp/internal/mail"
)

var ErrMIME = &mail.ReadFailure{Code: "invalid_mime", Message: "invalid or unsupported MIME content", Retryable: false}

type textPart struct {
	path []int
	body *protocol.BodyStructureSinglePart
}

// contentStructure selects one presentation and never descends into attached messages.
func contentStructure(tree protocol.BodyStructure) (*textPart, []mail.Attachment, error) {
	var chosen *textPart
	attachments := []mail.Attachment{}
	count := 0
	var visit func(protocol.BodyStructure, []int, int) error
	visit = func(node protocol.BodyStructure, path []int, depth int) error {
		count++
		if count > 256 || depth > 24 {
			return ErrReadLimit
		}
		if node == nil {
			return ErrMIME
		}
		switch b := node.(type) {
		case *protocol.BodyStructureMultiPart:
			if b == nil || len(b.Children) == 0 {
				return ErrMIME
			}
			if d := b.Disposition(); d != nil && strings.EqualFold(d.Value, "attachment") {
				attachments = append(attachments, mail.Attachment{Part: partName(path), MediaType: b.MediaType(), Filename: d.Params["filename"], EncodedBytes: -1})
				return nil
			}
			for i, child := range b.Children {
				p := append(append([]int(nil), path...), i+1)
				if err := visit(child, p, depth+1); err != nil {
					return err
				}
			}
		case *protocol.BodyStructureSinglePart:
			if b == nil {
				return ErrMIME
			}
			if len(path) == 0 {
				path = []int{1}
			}
			disposition := ""
			if d := b.Disposition(); d != nil {
				disposition = d.Value
			}
			mt := b.MediaType()
			if strings.EqualFold(disposition, "attachment") || b.Filename() != "" || (mt != "text/plain" && mt != "text/html") {
				attachments = append(attachments, mail.Attachment{Part: partName(path), Filename: b.Filename(), MediaType: mt, EncodedBytes: int64(b.Size), ContentID: b.ID})
				return nil
			}
			if chosen == nil || (chosen.body.MediaType() == "text/html" && mt == "text/plain") {
				chosen = &textPart{path, b}
			}
		default:
			return ErrMIME
		}
		return nil
	}
	err := visit(tree, nil, 0)
	return chosen, attachments, err
}
func partName(path []int) string {
	s := make([]string, len(path))
	for i, n := range path {
		s[i] = strconv.Itoa(n)
	}
	return strings.Join(s, ".")
}

func decodeText(raw []byte, charset, encoding string, limit int, sourceTruncated bool) (string, bool, error) {
	if charset == "" {
		charset = "us-ascii"
	}
	if sourceTruncated {
		switch strings.ToLower(encoding) {
		case "base64":
			raw = bytes.ReplaceAll(bytes.ReplaceAll(raw, []byte("\r"), nil), []byte("\n"), nil)
			raw = raw[:len(raw)/4*4]
		case "quoted-printable":
			if i := bytes.LastIndexByte(raw, '='); i >= 0 && len(raw)-i < 3 {
				raw = raw[:i]
			}
		}
	}
	var h message.Header
	h.SetContentType("text/plain", map[string]string{"charset": charset})
	h.Set("Content-Transfer-Encoding", encoding)
	entity, err := message.New(h, bytes.NewReader(raw))
	if err != nil {
		return "", false, ErrMIME
	}
	decoded, err := io.ReadAll(io.LimitReader(entity.Body, int64(limit)+1))
	// A bounded encoded prefix can end inside a base64 quantum or quoted-printable escape.
	if err != nil {
		return "", false, ErrMIME
	}
	truncated := sourceTruncated || len(decoded) > limit
	if len(decoded) > limit {
		decoded = decoded[:limit]
	}
	for i := 0; i < len(decoded); {
		if truncated && !utf8.FullRune(decoded[i:]) {
			decoded = decoded[:i]
			break
		}
		r, n := utf8.DecodeRune(decoded[i:])
		if r == utf8.RuneError && n == 1 {
			return "", false, ErrMIME
		}
		i += n
	}
	if !utf8.Valid(decoded) {
		return "", false, ErrMIME
	}
	return string(decoded), truncated, nil
}
