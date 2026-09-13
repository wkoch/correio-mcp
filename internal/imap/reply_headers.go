package imap

import (
	"bufio"
	"bytes"
	"mime"
	"net/mail"
	"net/textproto"
	"regexp"
	"strings"

	model "github.com/wkoch/correio-mcp/internal/mail"
)

func validThreadID(id string) bool {
	for _, r := range id {
		if r < 33 || r > 126 || strings.ContainsRune("()[]\\,;:\"", r) {
			return false
		}
	}
	parts := strings.Split(id, "@")
	if len(parts) != 2 {
		return false
	}
	for _, p := range parts {
		if p == "" || strings.HasPrefix(p, ".") || strings.HasSuffix(p, ".") || strings.Contains(p, "..") {
			return false
		}
	}
	return true
}

var messageIDPattern = regexp.MustCompile(`^<([^<>\s@]+@[^<>\s@]+)>$`)

func parseReplyHeaders(raw []byte, truncated bool) model.ReplyHeaders {
	h, err := textproto.NewReader(bufio.NewReader(bytes.NewReader(raw))).ReadMIMEHeader()
	status := func(k string) string {
		if truncated {
			return "truncated"
		}
		if err != nil {
			return "invalid"
		}
		if len(h.Values(k)) == 0 {
			return "missing"
		}
		if len(h.Values(k)) != 1 || h.Get(k) == "" {
			return "invalid"
		}
		return "valid"
	}
	addr := func(k string) model.AddressField {
		out := model.AddressField{Addresses: []model.Address{}, Status: status(k)}
		if out.Status != "valid" {
			return out
		}
		p := mail.AddressParser{WordDecoder: &mime.WordDecoder{}}
		aa, e := p.ParseList(h.Get(k))
		if e != nil || len(aa) > 200 {
			out.Status = "invalid"
			return out
		}
		for _, a := range aa {
			if strings.ContainsAny(a.Address, "\r\n\x00") {
				out.Status = "invalid"
				out.Addresses = nil
				return out
			}
			out.Addresses = append(out.Addresses, model.Address{Name: a.Name, Address: a.Address})
		}
		return out
	}
	ids := func(k string) model.IDField {
		out := model.IDField{Values: []string{}, Status: status(k)}
		if out.Status != "valid" {
			return out
		}
		for _, v := range strings.Fields(h.Get(k)) {
			m := messageIDPattern.FindStringSubmatch(v)
			if len(m) != 2 || len(v) > 998 || !validThreadID(m[1]) {
				out.Status = "invalid"
				out.Values = nil
				return out
			}
			out.Values = append(out.Values, m[1])
		}
		if len(out.Values) > 100 || (k == "Message-ID" && len(out.Values) != 1) {
			out.Status = "invalid"
			out.Values = nil
		}
		return out
	}
	return model.ReplyHeaders{From: addr("From"), Sender: addr("Sender"), ReplyTo: addr("Reply-To"), To: addr("To"), Cc: addr("Cc"), MessageID: ids("Message-ID"), InReplyTo: ids("In-Reply-To"), References: ids("References")}
}
