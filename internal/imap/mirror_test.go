package imap

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
)

func TestInventoryPersistentCursorHeadersAndReadOnly(t *testing.T) {
	var validity atomic.Uint32
	validity.Store(7)
	a, roots := localServer(t, func(c net.Conn) {
		io.WriteString(c, "* OK [CAPABILITY IMAP4rev1] ready\r\n")
		r := bufio.NewReader(c)
		for {
			line, e := r.ReadString('\n')
			if e != nil {
				return
			}
			p := strings.Fields(line)
			if len(p) < 2 {
				return
			}
			tag := p[0]
			switch p[1] {
			case "CAPABILITY":
				fmt.Fprintf(c, "* CAPABILITY IMAP4rev1\r\n%s OK done\r\n", tag)
			case "LOGIN":
				fmt.Fprintf(c, "%s OK done\r\n", tag)
			case "EXAMINE":
				fmt.Fprintf(c, "* 2 EXISTS\r\n* OK [UIDVALIDITY %d] valid\r\n* OK [UIDNEXT 3] next\r\n%s OK [READ-ONLY] done\r\n", validity.Load(), tag)
			case "UID":
				if p[2] == "SEARCH" {
					if strings.Contains(line, "UID 2") {
						fmt.Fprintf(c, "* SEARCH 2\r\n%s OK done\r\n", tag)
					} else {
						fmt.Fprintf(c, "* SEARCH 1 2\r\n%s OK done\r\n", tag)
					}
				} else if p[2] == "FETCH" {
					if strings.Contains(line, "BODY.PEEK[") {
						h := "In-Reply-To: <parent@example.test>\r\nReferences: <root@example.test> <parent@example.test>\r\n\r\n"
						fmt.Fprintf(c, "* 1 FETCH (UID %s BODY[HEADER.FIELDS (IN-REPLY-TO REFERENCES)]<0> {%d}\r\n%s)\r\n%s OK done\r\n", p[3], len(h), h, tag)
					} else {
						if !strings.Contains(line, "INTERNALDATE") || strings.Contains(line, "BODY[") {
							t.Error("unsafe/missing metadata", line)
							return
						}
						fmt.Fprintf(c, "* 1 FETCH (UID %s FLAGS () INTERNALDATE \"01-Jan-2000 10:00:00 +0000\" ENVELOPE (\"Sun, 2 Jan 2000 10:00:00 +0000\" \"Synthetic\" NIL NIL NIL NIL NIL NIL NIL NIL))\r\n%s OK done\r\n", p[3], tag)
					}
				} else {
					t.Error("remote write", line)
					return
				}
			case "LOGOUT":
				fmt.Fprintf(c, "* BYE done\r\n%s OK done\r\n", tag)
				return
			default:
				t.Error("remote write", line)
				return
			}
		}
	})
	s, _ := NewInspector(&fakeSecrets{}, Options{})
	s.rootCAs = roots
	p, e := s.Inventory(context.Background(), a, "INBOX", "", 1)
	if e != nil {
		t.Fatal(e)
	}
	if len(p.Messages) != 1 || p.Complete || p.Cursor == "" || p.Validity != 7 {
		t.Fatal(p)
	}
	m := p.Messages[0]
	if m.InternalDate.Day() != 1 || m.Date.Day() != 2 || len(m.References) != 2 || len(m.InReplyTo) != 1 || m.To != nil || m.Cc != nil {
		t.Fatal(m)
	}
	next, _ := NewInspector(&fakeSecrets{}, Options{})
	next.rootCAs = roots
	q, e := next.Inventory(context.Background(), a, "INBOX", p.Cursor, 1)
	if e != nil || !q.Complete || q.Messages[0].Reference.UID != 2 {
		t.Fatal(q, e)
	}
	validity.Store(8)
	if _, e = next.Inventory(context.Background(), a, "INBOX", p.Cursor, 1); !errors.Is(e, ErrStaleReference) {
		t.Fatal(e)
	}
}
