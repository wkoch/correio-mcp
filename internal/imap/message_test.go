package imap

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/mail"
	"io"
	"net"
	"strings"
	"testing"
)

func TestGetMessageReadOnlyAndIdentity(t *testing.T) {
	for _, mode := range []string{"normal", "truncated", "validity", "missing", "oversize", "html"} {
		t.Run(mode, func(t *testing.T) {
			a, roots := localServer(t, func(c net.Conn) {
				io.WriteString(c, "* OK [CAPABILITY IMAP4rev1] ready\r\n")
				r := bufio.NewReader(c)
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					p := strings.Fields(line)
					tag := p[0]
					switch p[1] {
					case "CAPABILITY":
						fmt.Fprintf(c, "* CAPABILITY IMAP4rev1\r\n%s OK done\r\n", tag)
					case "LOGIN":
						fmt.Fprintf(c, "%s OK done\r\n", tag)
					case "EXAMINE":
						fmt.Fprintf(c, "* 1 EXISTS\r\n* OK [UIDVALIDITY 7] valid\r\n%s OK [READ-ONLY] done\r\n", tag)
					case "UID":
						if mode == "validity" {
							t.Error("FETCH after stale identity")
							return
						}
						if !strings.Contains(line, "UID FETCH 2 ") {
							t.Errorf("wrong fetch: %s", line)
							return
						}
						if mode == "missing" {
							fmt.Fprintf(c, "%s OK done\r\n", tag)
							continue
						}
						if strings.Contains(line, "BODYSTRUCTURE") {
							subtype := "PLAIN"
							if mode == "html" {
								subtype = "HTML"
							}
							fmt.Fprintf(c, "* 1 FETCH (UID 2 FLAGS () ENVELOPE (NIL NIL NIL NIL NIL NIL NIL NIL NIL NIL) BODYSTRUCTURE ((\"TEXT\" \"%s\" (\"CHARSET\" \"UTF-8\") NIL NIL \"8BIT\" 9 1 NIL NIL NIL NIL)(\"APPLICATION\" \"PDF\" NIL NIL NIL \"BASE64\" 1000000000 NIL (\"ATTACHMENT\" (\"FILENAME\" \"large.pdf\")) NIL NIL) \"MIXED\" NIL NIL NIL NIL))\r\n%s OK done\r\n", subtype, tag)
						} else if strings.Contains(line, "BODY.PEEK[HEADER]") {
							fmt.Fprintf(c, "* 1 FETCH (UID 2 BODY[HEADER]<0> {2}\r\n\r\n)\r\n%s OK done\r\n", tag)
						} else {
							if !strings.Contains(line, "BODY.PEEK[1]<0.") {
								t.Errorf("unsafe body fetch: %s", line)
								return
							}
							raw := "Olá mundo"
							if mode == "oversize" {
								raw = strings.Repeat("x", 400000)
							}
							fmt.Fprintf(c, "* 1 FETCH (UID 2 BODY[1]<0> {%d}\r\n%s)\r\n%s OK done\r\n", len(raw), raw, tag)
						}
					case "LOGOUT":
						fmt.Fprintf(c, "* BYE done\r\n%s OK done\r\n", tag)
						return
					default:
						t.Errorf("unexpected mutation/command: %s", line)
						return
					}
				}
			})
			s, _ := NewInspector(&fakeSecrets{}, Options{})
			s.rootCAs = roots
			ref := mail.Reference{AccountID: a.ID, Folder: "INBOX", UIDValidity: 7, UID: 2}
			if mode == "validity" {
				ref.UIDValidity = 8
			}
			limit := 64
			if mode == "truncated" {
				limit = 5
			}
			got, err := s.GetMessage(context.Background(), a, ref, limit)
			switch mode {
			case "validity":
				if !errors.Is(err, ErrStaleReference) {
					t.Fatal(err)
				}
			case "missing":
				if !errors.Is(err, ErrMessageNotFound) {
					t.Fatal(err)
				}
			case "oversize":
				if !errors.Is(err, ErrReadLimit) {
					t.Fatal(err)
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
				want := "Olá mundo"
				if mode == "truncated" {
					want = "Olá "
				}
				if got.Body != want || got.Truncated != (mode == "truncated") || got.Reference != ref || !got.Untrusted || len(got.Attachments) != 1 || got.Attachments[0].Filename != "large.pdf" || got.Subject != "" || got.MessageID != "" || len(got.Flags) != 0 {
					t.Fatalf("bad content: %+v", got)
				}
				if mode == "html" && got.MediaType != "text/html" {
					t.Fatal(got.MediaType)
				}
			}
		})
	}
}

func TestGetMessageValidationBeforeCredentials(t *testing.T) {
	secrets := &fakeSecrets{}
	s, _ := NewInspector(secrets, Options{})
	for _, tc := range []struct {
		ref   mail.Reference
		limit int
	}{
		{mail.Reference{}, 64},
		{mail.Reference{AccountID: "other", Folder: "INBOX", UIDValidity: 7, UID: 2}, 64},
		{mail.Reference{AccountID: "test", Folder: "INBOX", UIDValidity: 7, UID: 2}, -1},
		{mail.Reference{AccountID: "test", Folder: "INBOX", UIDValidity: 7, UID: 2}, 65537},
	} {
		if _, err := s.GetMessage(context.Background(), config.Account{ID: "test"}, tc.ref, tc.limit); err == nil {
			t.Fatal("accepted invalid input")
		}
	}
	if secrets.calls.Load() != 0 {
		t.Fatal("credentials accessed")
	}
}
