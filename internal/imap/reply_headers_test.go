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
