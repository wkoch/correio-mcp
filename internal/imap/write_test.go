package imap

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/wkoch/correio-mcp/internal/journal"
	"github.com/wkoch/correio-mcp/internal/mail"
	"path/filepath"
)

type writePeer struct {
	mu              sync.Mutex
	folder          bool
	flags           map[string]bool
	creates, stores int
	mode            string
}

func (p *writePeer) serve(t *testing.T, c net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	io.WriteString(c, "* OK [CAPABILITY IMAP4rev1] ready\r\n")
	r := bufio.NewReader(c)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		v := strings.Fields(line)
		tag := v[0]
		switch v[1] {
		case "CAPABILITY":
			fmt.Fprintf(c, "* CAPABILITY IMAP4rev1\r\n%s OK done\r\n", tag)
		case "LOGIN":
			fmt.Fprintf(c, "%s OK done\r\n", tag)
		case "LIST":
			if p.folder {
				io.WriteString(c, "* LIST () \"/\" \"Projetos/&AMc-\"\r\n")
			}
			fmt.Fprintf(c, "%s OK done\r\n", tag)
		case "CREATE":
			p.creates++
			p.folder = true
			if p.mode == "drop-create" {
				return
			}
			fmt.Fprintf(c, "%s OK done\r\n", tag)
		case "SELECT":
			if p.mode == "unsupported" {
				fmt.Fprintf(c, "* 2 EXISTS\r\n* OK [UIDVALIDITY 7] valid\r\n* OK [PERMANENTFLAGS (\\Draft)] flags\r\n%s OK [READ-WRITE] done\r\n", tag)
				continue
			}
			fmt.Fprintf(c, "* 2 EXISTS\r\n* OK [UIDVALIDITY 7] valid\r\n* OK [PERMANENTFLAGS (\\Seen \\Answered \\Flagged \\Draft)] flags\r\n%s OK [READ-WRITE] done\r\n", tag)
		case "UID":
			if len(v) < 4 || v[3] != "2" {
				t.Errorf("unscoped command: %s", line)
				return
			}
			if v[2] == "FETCH" {
				if p.mode == "missing-flags" {
					fmt.Fprintf(c, "* 1 FETCH (UID 2)\r\n%s OK done\r\n", tag)
					continue
				}
				if p.mode != "missing" {
					flags := []string{"\\Deleted", "custom"}
					for f, yes := range p.flags {
						if yes {
							flags = append(flags, f)
						}
					}
					fmt.Fprintf(c, "* 1 FETCH (UID 2 FLAGS (%s))\r\n", strings.Join(flags, " "))
				}
				fmt.Fprintf(c, "%s OK done\r\n", tag)
			} else if v[2] == "STORE" {
				p.stores++
				if p.mode != "ignore" {
					for _, f := range []string{"\\Seen", "\\Flagged", "\\Answered", "\\Draft"} {
						if strings.Contains(line, f) {
							p.flags[f] = strings.Contains(line, "+FLAGS")
						}
					}
				}
				if p.mode == "drop-store" {
					return
				}
				if !strings.Contains(line, "+FLAGS.SILENT") && !strings.Contains(line, "-FLAGS.SILENT") {
					t.Errorf("destructive flag replacement: %s", line)
				}
				fmt.Fprintf(c, "%s OK done\r\n", tag)
			} else {
				t.Errorf("unexpected UID command: %s", line)
				return
			}
		case "LOGOUT":
			if p.mode == "drop-logout" {
				return
			}
			fmt.Fprintf(c, "* BYE done\r\n%s OK done\r\n", tag)
			return
		default:
			t.Errorf("unexpected mutation/expunge: %s", line)
			return
		}
	}
}
func TestCreateFolderVerificationAndReplay(t *testing.T) {
	for _, mode := range []string{"normal", "exists", "drop-create", "drop-logout"} {
		t.Run(mode, func(t *testing.T) {
			peer := &writePeer{mode: mode, folder: mode == "exists"}
			a, roots := localServer(t, func(c net.Conn) { peer.serve(t, c) })
			s, _ := NewInspector(&fakeSecrets{}, writeOptions(t))
			s.rootCAs = roots
			got, err := s.CreateFolder(context.Background(), a, "Projetos/Ç", "create1")
			if err != nil {
				t.Fatal(err)
			}
			want := "created"
			if mode == "exists" {
				want = "already_exists"
			}
			if mode == "drop-create" {
				want = "uncertain"
			}
			if got.Status != want {
				t.Fatalf("%+v", got)
			}
			again, err := s.CreateFolder(context.Background(), a, "Projetos/Ç", "create1")
			if err != nil || again.Status != want {
				t.Fatalf("%+v %v", again, err)
			}
			if _, err := s.CreateFolder(context.Background(), a, "Other", "create1"); !errors.Is(err, ErrOperationConflict) {
				t.Fatal(err)
			}
			peer.mu.Lock()
			defer peer.mu.Unlock()
			expected := 1
			if mode == "exists" {
				expected = 0
			}
			if peer.creates != expected {
				t.Fatal(peer.creates)
			}
		})
	}
}
func TestSetFlagsVerificationIdentityAndReplay(t *testing.T) {
	for _, mode := range []string{"normal", "stale", "missing", "drop-store", "ignore", "noop", "unsupported", "drop-logout"} {
		t.Run(mode, func(t *testing.T) {
			peer := &writePeer{mode: mode, flags: map[string]bool{"\\Flagged": true}}
			if mode == "noop" {
				peer.flags = map[string]bool{"\\Seen": true}
			}
			a, roots := localServer(t, func(c net.Conn) { peer.serve(t, c) })
			s, _ := NewInspector(&fakeSecrets{}, writeOptions(t))
			s.rootCAs = roots
			ref := mail.Reference{AccountID: a.ID, Folder: "INBOX", UIDValidity: 7, UID: 2}
			if mode == "stale" {
				ref.UIDValidity = 8
			}
			q := mail.FlagChange{OperationID: "flags1", References: []mail.Reference{ref}, Add: []string{"\\Seen"}, Remove: []string{"\\Flagged"}}
			got, err := s.SetFlags(context.Background(), a, q)
			if err != nil {
				t.Fatal(err)
			}
			want := "succeeded"
			switch mode {
			case "stale", "missing", "unsupported":
				want = "failed"
			case "drop-store", "ignore":
				want = "uncertain"
			case "noop":
				want = "unchanged"
			}
			if len(got.Items) != 1 || got.Items[0].Status != want {
				t.Fatalf("%+v", got)
			}
			if mode == "normal" && (!containsFlag(got.Items[0].Flags, "\\Deleted") || !containsFlag(got.Items[0].Flags, "custom")) {
				t.Fatal("unrelated flags lost")
			}
			got.Items[0].Status = "tampered"
			again, err := s.SetFlags(context.Background(), a, q)
			if err != nil || again.Items[0].Status != want {
				t.Fatalf("%+v %v", again, err)
			}
			peer.mu.Lock()
			defer peer.mu.Unlock()
			max := 2
			if mode == "stale" || mode == "missing" || mode == "noop" || mode == "unsupported" {
				max = 0
			}
			if peer.stores > max {
				t.Fatal("replayed write", peer.stores)
			}
		})
	}
}
func TestWriteValidationBeforeCredentials(t *testing.T) {
	secrets := &fakeSecrets{}
	s, _ := NewInspector(secrets, Options{})
	a, _ := localServer(t, func(c net.Conn) { t.Error("unexpected connection") })
	ref := mail.Reference{AccountID: a.ID, Folder: "INBOX", UIDValidity: 7, UID: 2}
	for _, flag := range []string{"\\Deleted", "\\Recent", "custom"} {
		_, err := s.SetFlags(context.Background(), a, mail.FlagChange{OperationID: "x", References: []mail.Reference{ref}, Add: []string{flag}})
		if err == nil {
			t.Fatal("unsafe flag accepted")
		}
	}
	if _, err := s.CreateFolder(context.Background(), a, "bad\r\nfolder", "x"); err == nil {
		t.Fatal("invalid folder accepted")
	}
	if secrets.calls.Load() != 0 {
		t.Fatal("credentials accessed")
	}
}

func TestMissingFlagsStopsBeforeStore(t *testing.T) {
	peer := &writePeer{mode: "missing-flags", flags: map[string]bool{}}
	a, roots := localServer(t, func(c net.Conn) { peer.serve(t, c) })
	s, _ := NewInspector(&fakeSecrets{}, writeOptions(t))
	s.rootCAs = roots
	q := mail.FlagChange{OperationID: "missingflags", References: []mail.Reference{{AccountID: a.ID, Folder: "INBOX", UIDValidity: 7, UID: 2}}, Add: []string{"\\Seen"}}
	if _, err := s.SetFlags(context.Background(), a, q); !errors.Is(err, ErrProtocol) {
		t.Fatalf("missing FLAGS accepted: %v", err)
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	if peer.stores != 0 {
		t.Fatal("STORE without flags")
	}
}
func TestConcurrentReplayAndPartialResults(t *testing.T) {
	peer := &writePeer{mode: "drop-store", flags: map[string]bool{}}
	a, roots := localServer(t, func(c net.Conn) { peer.serve(t, c) })
	s, _ := NewInspector(&fakeSecrets{}, writeOptions(t))
	s.rootCAs = roots
	q := mail.FlagChange{OperationID: "partial", References: []mail.Reference{{AccountID: a.ID, Folder: "INBOX", UIDValidity: 7, UID: 2}, {AccountID: a.ID, Folder: "INBOX", UIDValidity: 7, UID: 3}}, Add: []string{"\\Seen"}}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := s.SetFlags(context.Background(), a, q)
			if err != nil || len(got.Items) != 2 || got.Items[0].Status != "uncertain" || got.Items[1].Status != "not_attempted" {
				t.Errorf("%+v %v", got, err)
			}
		}()
	}
	wg.Wait()
	peer.mu.Lock()
	defer peer.mu.Unlock()
	if peer.stores != 1 {
		t.Fatal("duplicated write", peer.stores)
	}
}

func TestWriteRequiresDurableJournal(t *testing.T) {
	a, _ := localServer(t, func(c net.Conn) { t.Error("write connected without journal") })
	secrets := &fakeSecrets{}
	s, _ := NewInspector(secrets, Options{})
	if _, err := s.CreateFolder(context.Background(), a, "New", "op"); !errors.Is(err, ErrJournalRequired) {
		t.Fatal(err)
	}
	if secrets.calls.Load() != 0 {
		t.Fatal("credentials accessed")
	}
}

func writeOptions(t *testing.T) Options {
	t.Helper()
	store, err := journal.Open(filepath.Join(t.TempDir(), "journal"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return Options{Journal: store}
}

func TestWriteReplayAfterJournalReopen(t *testing.T) {
	for _, mode := range []string{"normal", "drop-create"} {
		t.Run(mode, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "journal")
			store, err := journal.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			peer := &writePeer{mode: mode}
			a, roots := localServer(t, func(c net.Conn) { peer.serve(t, c) })
			s, _ := NewInspector(&fakeSecrets{}, Options{Journal: store})
			s.rootCAs = roots
			first, err := s.CreateFolder(context.Background(), a, "Projetos/Ç", "reopen")
			if err != nil {
				t.Fatal(err)
			}
			store.Close()
			store, err = journal.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			secrets := &fakeSecrets{}
			s, _ = NewInspector(secrets, Options{Journal: store})
			second, err := s.CreateFolder(context.Background(), a, "Projetos/Ç", "reopen")
			if err != nil || second.Status != first.Status {
				t.Fatalf("%+v %v", second, err)
			}
			if secrets.calls.Load() != 0 {
				t.Fatal("replay accessed credentials")
			}
			peer.mu.Lock()
			defer peer.mu.Unlock()
			if peer.creates != 1 {
				t.Fatal("duplicate CREATE")
			}
		})
	}
}
