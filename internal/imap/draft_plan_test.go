package imap

import (
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/mail"
	"testing"
)

func TestDraftRecipients(t *testing.T) {
	a := config.Account{Email: "me@example.org", Aliases: []string{"alias@example.org"}}
	m := mail.MessageContent{MessageSummary: mail.MessageSummary{Subject: "Reunião"}, Headers: parseReplyHeaders([]byte("From: other@example.org\r\nReply-To: reply@example.org\r\nTo: me@example.org, friend@example.org\r\nCc: alias@example.org, FRIEND@example.org, cc@example.org\r\nMessage-ID: <original@example.org>\r\n\r\n"), false)}
	p, e := composeDraft(a, mail.DraftRequest{Mode: "reply_all", Sender: a.Email, Body: "Olá!"}, m)
	if e != nil || len(p.To) != 2 || len(p.Cc) != 1 || p.To[0] != "reply@example.org" || p.Cc[0] != "cc@example.org" || len(p.Warnings) == 0 {
		t.Fatalf("%+v %v", p, e)
	}
	m.Headers.From = parseReplyHeaders([]byte("From: alias@example.org\r\n\r\n"), false).From
	p, e = composeDraft(a, mail.DraftRequest{Mode: "reply", Sender: a.Email, Body: "Olá!"}, m)
	if e != nil || len(p.Blockers) == 0 {
		t.Fatal("self reply not blocked")
	}
	for _, q := range []mail.DraftRequest{{Mode: "reply", Sender: "evil@example.org", Body: "x"}, {Mode: "reply", Sender: a.Email, Subject: strptr("x\r\nBcc: evil@example.org")}, {Mode: "reply", Sender: a.Email, Attachments: []string{"x"}}} {
		if _, e := composeDraft(a, q, m); e == nil {
			t.Fatal("unsafe input accepted")
		}
	}
}
func strptr(v string) *string { return &v }

func TestDraftOverridesAndQuoteSafety(t *testing.T) {
	a := config.Account{Email: "me@example.org"}
	m := mail.MessageContent{MessageSummary: mail.MessageSummary{Subject: "Discussão"}, Headers: parseReplyHeaders([]byte("From: other@example.org\r\nTo: me@example.org\r\nCc: bad\r\nMessage-ID: broken\r\nReferences: <root@example.org> injected\r\n\r\n"), false), Body: "Histórico\nLinha dois", MediaType: "text/plain"}
	q := mail.DraftRequest{Mode: "reply_all", Sender: a.Email, Body: "Olá\r\nPróxima linha", Quote: true}
	p, e := composeDraft(a, q, m)
	if e != nil || len(p.Blockers) == 0 {
		t.Fatal("invalid Cc not blocked", p, e)
	}
	to := []string{"new@example.org"}
	cc := []string{}
	q.To = &to
	q.Cc = &cc
	q.Subject = strptr("Assunto explícito")
	p, e = composeDraft(a, q, m)
	if e != nil || len(p.Blockers) > 0 || len(p.InReplyTo) > 0 || len(p.References) > 0 || p.Body != "Olá\nPróxima linha\n\n> Histórico\n> Linha dois" {
		t.Fatal(p, e)
	}
	for _, mt := range []string{"text/html", "text/plain"} {
		m.MediaType = mt
		m.Truncated = mt == "text/plain"
		p, e = composeDraft(a, q, m)
		if e != nil || len(p.Blockers) == 0 {
			t.Fatal("unsafe quote accepted", p, e)
		}
	}
	to[0] = "a@example.org\r\nBcc: b@example.org"
	if _, e = composeDraft(a, q, m); e == nil {
		t.Fatal("recipient injection")
	}
	q.HTML = "<p>x</p>"
	if _, e = composeDraft(a, q, m); e != ErrDraftUnsupported {
		t.Fatal(e)
	}
}
