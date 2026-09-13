package imap

import "testing"

func TestReplyHeadersStrictAndExplicit(t *testing.T) {
	h := parseReplyHeaders([]byte("From: José <jose@example.org>\r\nReply-To: reply@example.org\r\nTo: me@example.org\r\nCc: cc@example.org\r\nMessage-ID: <a@example.org>\r\nReferences: <root@example.org>\r\n\r\n"), false)
	if h.Cc.Status != "valid" || h.Cc.Addresses[0].Address != "cc@example.org" || h.From.Addresses[0].Name != "José" || h.Sender.Status != "missing" || h.MessageID.Values[0] != "a@example.org" {
		t.Fatalf("bad headers: %+v", h)
	}
	for _, raw := range []string{"Cc: broken\r\n\r\n", "Cc: a@example.org\r\nCc: b@example.org\r\n\r\n"} {
		if parseReplyHeaders([]byte(raw), false).Cc.Status != "invalid" {
			t.Fatal("accepted invalid Cc")
		}
	}
	if parseReplyHeaders([]byte("Cc: a@example.org"), true).Cc.Status != "truncated" {
		t.Fatal("lost truncation")
	}
}

func TestReplyHeadersRejectInvalidThreadIDs(t *testing.T) {
	for _, id := range []string{"<a\x00@example.org>", "<a()@example.org>", "<a..b@example.org>", "<á@example.org>"} {
		h := parseReplyHeaders([]byte("Message-ID: "+id+"\r\n\r\n"), false)
		if h.MessageID.Status != "invalid" {
			t.Fatalf("invalid Message-ID accepted: %q", id)
		}
	}
}

func FuzzReplyHeaders(f *testing.F) {
	f.Add([]byte("From: a@example.org\r\nMessage-ID: <a@example.org>\r\n\r\n"))
	f.Add([]byte("Reply-To: bad\r\nCc: =?utf-8?q?Jos=C3=A9?= <jose@example.org>\r\n\r\n"))
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 32768 {
			return
		}
		h := parseReplyHeaders(raw, false)
		for _, field := range []struct {
			status string
			values []string
		}{{h.MessageID.Status, h.MessageID.Values}, {h.InReplyTo.Status, h.InReplyTo.Values}, {h.References.Status, h.References.Values}} {
			if field.status == "valid" {
				for _, id := range field.values {
					for _, r := range id {
						if r < 33 || r > 126 {
							t.Fatal("unsafe outbound threading")
						}
					}
				}
			}
		}
	})
}
