package imap

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"github.com/wkoch/correio-mcp/internal/config"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func readServer(t *testing.T, c net.Conn, validity uint32, overrides ...string) {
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
		case "LIST":
			if len(overrides) > 1 {
				fmt.Fprintf(c, "%s\r\n%s OK done\r\n", overrides[1], tag)
				continue
			}
			fmt.Fprintf(c, "* LIST (\\Noselect) \"/\" \"Archive\"\r\n* LIST () NIL \"INBOX\"\r\n* LIST () \"/\" \"Projetos/&AMc-\"\r\n%s OK done\r\n", tag)
		case "EXAMINE":
			fmt.Fprintf(c, "* 3 EXISTS\r\n* OK [UIDVALIDITY %d] valid\r\n* OK [UIDNEXT 10] next\r\n%s OK [READ-ONLY] done\r\n", validity, tag)
		case "UID":
			if p[2] == "SEARCH" {
				if len(overrides) > 0 && overrides[0] == "reject" {
					fmt.Fprintf(c, "%s NO synthetic-private-server-text\r\n", tag)
					continue
				}
				if len(overrides) > 0 {
					fmt.Fprintf(c, "%s\r\n%s OK done\r\n", overrides[0], tag)
					continue
				}
				var lo, hi uint32
				for i, part := range p {
					if part == "UID" && i > 2 && i+1 < len(p) {
						fmt.Sscanf(p[i+1], "%d:%d", &lo, &hi)
					}
				}
				io.WriteString(c, "* SEARCH")
				for _, uid := range []uint32{2, 5, 9} {
					if uid >= lo && uid <= hi {
						fmt.Fprintf(c, " %d", uid)
					}
				}
				fmt.Fprintf(c, "\r\n%s OK done\r\n", tag)
			} else if p[2] == "FETCH" {
				for _, uid := range []string{"2", "5", "9"} {
					if strings.Contains(p[3], uid) {
						fmt.Fprintf(c, "* 1 FETCH (UID %s FLAGS (\\Seen) ENVELOPE (NIL \"Synthetic\" NIL NIL NIL NIL NIL NIL NIL NIL))\r\n", uid)
					}
				}
				fmt.Fprintf(c, "%s OK done\r\n", tag)
			} else {
				t.Errorf("unexpected command %s", p[2])
				return
			}
		case "LOGOUT":
			fmt.Fprintf(c, "* BYE done\r\n%s OK done\r\n", tag)
			return
		default:
			t.Errorf("write or unexpected command %s", p[1])
			return
		}
	}
}

func TestReadFoldersAndSearchPages(t *testing.T) {
	a, roots := localServer(t, func(c net.Conn) { readServer(t, c, 7) })
	s, _ := NewInspector(&fakeSecrets{}, Options{})
	s.rootCAs = roots
	folders, err := s.ListFolders(context.Background(), a, "", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(folders.Folders) != 2 || folders.Folders[0].Selectable || folders.Folders[1].Delimiter != "" || folders.NextCursor == "" {
		t.Fatalf("bad folder page: %+v", folders)
	}
	last, err := s.ListFolders(context.Background(), a, folders.NextCursor, 2)
	if err != nil || len(last.Folders) != 1 || last.Folders[0].Name != "Projetos/Ç" {
		t.Fatalf("Unicode/page: %+v %v", last, err)
	}
	q := SearchQuery{Folder: "INBOX", Limit: 2}
	page, err := s.SearchMessages(context.Background(), a, q)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Messages) != 2 || page.Messages[0].Reference.UID != 2 || page.Messages[0].Reference.UIDValidity != 7 || page.Messages[0].Subject != "Synthetic" || page.NextCursor == "" {
		t.Fatalf("bad search: %+v", page)
	}
	q.Cursor = page.NextCursor
	next, err := s.SearchMessages(context.Background(), a, q)
	if err != nil || len(next.Messages) != 1 || next.Messages[0].Reference.UID != 9 || next.NextCursor != "" {
		t.Fatalf("next search: %+v %v", next, err)
	}
	q.Folder = "Archive"
	if _, err = s.SearchMessages(context.Background(), a, q); !errors.Is(err, ErrCursor) {
		t.Fatalf("cross-folder cursor: %v", err)
	}
	q.Folder = "INBOX"
	q.Cursor += "x"
	if _, err = s.SearchMessages(context.Background(), a, q); !errors.Is(err, ErrCursor) {
		t.Fatalf("tampered cursor: %v", err)
	}
}

func TestSearchRejectsChangedValidity(t *testing.T) {
	var validity atomic.Uint32
	validity.Store(7)
	a, roots := localServer(t, func(c net.Conn) { readServer(t, c, validity.Load()) })
	s, _ := NewInspector(&fakeSecrets{}, Options{})
	s.rootCAs = roots
	q := SearchQuery{Folder: "INBOX", Limit: 1}
	page, err := s.SearchMessages(context.Background(), a, q)
	if err != nil {
		t.Fatal(err)
	}
	validity.Store(8)
	q.Cursor = page.NextCursor
	if _, err = s.SearchMessages(context.Background(), a, q); !errors.Is(err, ErrCursor) {
		t.Fatalf("stale identity: %v", err)
	}
}

func TestReadValidationBeforeCredentials(t *testing.T) {
	secrets := &fakeSecrets{}
	s, _ := NewInspector(secrets, Options{})
	for _, q := range []SearchQuery{{Folder: ""}, {Folder: "INBOX", Limit: 201}, {Folder: "INBOX", Since: "yesterday"}, {Folder: "INBOX", Since: "2026-09-11", Before: "2026-09-10"}, {Folder: "INBOX", Subject: "line\n"}, {Folder: "INBOX", Flags: []string{"unknown"}}} {
		if _, err := s.SearchMessages(context.Background(), config.Account{}, q); err == nil {
			t.Fatalf("accepted invalid query: %+v", q)
		}
	}
	if secrets.calls.Load() != 0 {
		t.Fatal("invalid query read credentials")
	}
}

func TestSearchCriteriaDatesHeadersAndFlags(t *testing.T) {
	q := SearchQuery{Folder: "Projetos/Ç", Since: "2026-09-01", Before: "2026-09-12", From: "sender@example.test", To: "to@example.test", Subject: "ação", Flags: []string{`\Flagged`}, NotFlags: []string{`\Seen`}}
	c, err := searchCriteria(q)
	if err != nil || c.Since.Day() != 1 || c.Before.Day() != 12 || len(c.Header) != 3 || len(c.Flag) != 1 || len(c.NotFlag) != 1 {
		t.Fatalf("criteria: %+v %v", c, err)
	}
}

func TestSearchEmptyAndInvalidResponses(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		validity       uint32
		want           error
	}{
		{"empty", "* SEARCH", 7, nil},
		{"rejected", "reject", 7, ErrRead},
		{"outside window", "* SEARCH 4000000000", 7, ErrProtocol},
		{"missing validity", "* SEARCH", 0, ErrProtocol},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, roots := localServer(t, func(c net.Conn) { readServer(t, c, tc.validity, tc.response) })
			s, _ := NewInspector(&fakeSecrets{}, Options{})
			s.rootCAs = roots
			page, err := s.SearchMessages(context.Background(), a, SearchQuery{Folder: "Other/Ç"})
			if !errors.Is(err, tc.want) || len(page.Messages) != 0 {
				t.Fatalf("result: %+v %v", page, err)
			}
		})
	}
}

func TestCursorsRejectAccountQueryAndFolderChanges(t *testing.T) {
	var changed atomic.Bool
	a, roots := localServer(t, func(c net.Conn) {
		if changed.Load() {
			readServer(t, c, 7, "* SEARCH", `* LIST () "/" "New"`)
		} else {
			readServer(t, c, 7)
		}
	})
	s, _ := NewInspector(&fakeSecrets{}, Options{})
	s.rootCAs = roots
	folders, err := s.ListFolders(context.Background(), a, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	other := a
	other.ID = "other"
	other.CredentialRef = "other"
	if _, err = s.ListFolders(context.Background(), other, folders.NextCursor, 1); !errors.Is(err, ErrCursor) {
		t.Fatal(err)
	}
	q := SearchQuery{Folder: "INBOX", Limit: 1}
	page, err := s.SearchMessages(context.Background(), a, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Cursor = page.NextCursor
	q.Subject = "different"
	if _, err = s.SearchMessages(context.Background(), a, q); !errors.Is(err, ErrCursor) {
		t.Fatal(err)
	}
	changed.Store(true)
	if _, err = s.ListFolders(context.Background(), a, folders.NextCursor, 1); !errors.Is(err, ErrCursor) {
		t.Fatal(err)
	}
}

type recordingConn struct {
	net.Conn
	mu       sync.Mutex
	requests strings.Builder
}

func (c *recordingConn) Read(b []byte) (int, error) {
	n, e := c.Conn.Read(b)
	c.mu.Lock()
	c.requests.Write(b[:n])
	c.mu.Unlock()
	return n, e
}
func (c *recordingConn) recorded() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.requests.String()
}

func TestSearchWireFiltersAndReadOnlyAcrossFolders(t *testing.T) {
	requests := make(chan *recordingConn, 2)
	a, roots := localServer(t, func(c net.Conn) { r := &recordingConn{Conn: c}; requests <- r; readServer(t, r, 7) })
	s, _ := NewInspector(&fakeSecrets{}, Options{})
	s.rootCAs = roots
	for _, folder := range []string{"INBOX", "Projetos/Ç"} {
		page, err := s.SearchMessages(context.Background(), a, SearchQuery{Folder: folder, Since: "2026-09-01", Before: "2026-09-12", From: "sender@example.test", To: "to@example.test", Subject: "Synthetic", Flags: []string{`\Flagged`}, NotFlags: []string{`\Seen`}})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Messages) != 3 || page.Messages[0].Reference.Folder != folder || len(page.Messages[0].Flags) != 1 || page.Messages[0].Flags[0] != `\Seen` {
			t.Fatalf("identity/flags: %+v", page)
		}
		wire := (<-requests).recorded()
		for _, part := range []string{"EXAMINE ", "UID SEARCH ", `SINCE "1-Sep-2026"`, `BEFORE "12-Sep-2026"`, "sender@example.test", "to@example.test", "Synthetic", "FLAGGED", "UNSEEN", "UID FETCH "} {
			if !strings.Contains(wire, part) {
				t.Errorf("missing expected command/filter %q", part)
			}
		}
		for _, part := range []string{" SELECT ", " STORE ", "BODY[", " EXPUNGE"} {
			if strings.Contains(wire, part) {
				t.Errorf("unexpected mutating command %q", part)
			}
		}
	}
}
