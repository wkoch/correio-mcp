package imap

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/wkoch/correio-mcp/internal/journal"
	"github.com/wkoch/correio-mcp/internal/mail"
)

type uidPlusPeer struct {
	mu                       sync.Mutex
	mode                     string
	copied, deleted, removed bool
	unrelatedDeleted         bool
	copies, stores, expunges int
	checkpoint               func(string)
}

func (p *uidPlusPeer) serve(t *testing.T, c net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	io.WriteString(c, "* OK ready\r\n")
	r := bufio.NewReader(c)
	folder := ""
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		v := strings.Fields(line)
		tag := v[0]
		switch v[1] {
		case "CAPABILITY":
			fmt.Fprintf(c, "* CAPABILITY IMAP4rev1 UIDPLUS\r\n%s OK done\r\n", tag)
		case "LOGIN":
			fmt.Fprintf(c, "%s OK done\r\n", tag)
		case "SELECT", "EXAMINE":
			folder = strings.Trim(v[2], "\"")
			if p.copied && p.mode == "lost-uidplus" && folder == "INBOX" {
				io.WriteString(c, "* CAPABILITY IMAP4rev1\r\n")
			}
			validity := 7
			if folder == "Archive" {
				validity = 8
			}
			if p.copied && p.mode == "stale-source" && folder == "INBOX" {
				validity = 99
			}
			if p.copied && p.mode == "stale-destination" && folder == "Archive" {
				validity = 99
			}
			flags := "\\Seen \\Deleted"
			if p.mode == "no-deleted" {
				flags = "\\Seen"
			}
			fmt.Fprintf(c, "* 2 EXISTS\r\n* OK [UIDVALIDITY %d] valid\r\n* OK [PERMANENTFLAGS (%s)] flags\r\n%s OK done\r\n", validity, flags, tag)
		case "UID":
			switch v[2] {
			case "FETCH":
				found := folder == "INBOX" && v[3] == "2" && !p.removed || folder == "Archive" && v[3] == "22" && p.copied && p.mode != "missing-copy"
				flags := "\\Seen custom"
				if p.deleted {
					flags += " \\Deleted"
				}
				if found {
					fmt.Fprintf(c, "* 1 FETCH (UID %s FLAGS (%s))\r\n", v[3], flags)
				}
				fmt.Fprintf(c, "%s OK done\r\n", tag)
			case "COPY":
				if folder != "INBOX" || v[3] != "2" || strings.Trim(v[4], "\"") != "Archive" {
					t.Errorf("unscoped COPY: %s", line)
					return
				}
				p.checkpoint("copy_not_verified")
				p.copies++
				p.copied = true
				if p.mode == "drop-copy" {
					return
				}
				if p.mode == "no-mapping" {
					fmt.Fprintf(c, "%s OK done\r\n", tag)
					continue
				}
				source := 2
				if p.mode == "bad-mapping" {
					source = 3
				}
				fmt.Fprintf(c, "%s OK [COPYUID 8 %d 22] copied\r\n", tag, source)
			case "STORE":
				if folder != "INBOX" || v[3] != "2" || !strings.Contains(line, "+FLAGS.SILENT (\\Deleted)") {
					t.Errorf("unsafe STORE: %s", line)
					return
				}
				p.checkpoint("delete_not_verified")
				p.stores++
				if p.mode != "ignore-store" {
					p.deleted = true
				}
				if p.mode == "drop-store" {
					return
				}
				if p.mode == "lost-uidplus-after-store" {
					io.WriteString(c, "* CAPABILITY IMAP4rev1\r\n")
				}
				fmt.Fprintf(c, "%s OK done\r\n", tag)
			case "EXPUNGE":
				if folder != "INBOX" || len(v) != 4 || v[3] != "2" {
					t.Errorf("unscoped expunge: %s", line)
					return
				}
				p.checkpoint("expunge_not_verified")
				p.expunges++
				if p.deleted && p.mode != "ignore-expunge" {
					p.removed = true
				}
				if p.mode == "drop-expunge" {
					return
				}
				if p.removed {
					io.WriteString(c, "* 1 EXPUNGE\r\n")
				}
				fmt.Fprintf(c, "%s OK done\r\n", tag)
			default:
				t.Errorf("unexpected UID command: %s", line)
				return
			}
		case "LOGOUT":
			fmt.Fprintf(c, "* BYE done\r\n%s OK done\r\n", tag)
			return
		default:
			if v[1] == "EXPUNGE" {
				p.unrelatedDeleted = false
			}
			t.Errorf("unsafe command: %s", line)
			return
		}
	}
}

func TestUIDPlusScopedMoveAndReplay(t *testing.T) {
	for _, mode := range []string{"normal", "drop-copy", "no-mapping", "bad-mapping", "missing-copy", "stale-source", "stale-destination", "no-deleted", "drop-store", "ignore-store", "drop-expunge", "ignore-expunge", "already-deleted", "lost-uidplus", "lost-uidplus-after-store"} {
		t.Run(mode, func(t *testing.T) {
			peer := &uidPlusPeer{mode: mode, unrelatedDeleted: true}
			peer.deleted = mode == "already-deleted"
			a, roots := localServer(t, func(c net.Conn) { peer.serve(t, c) })
			dir := t.TempDir() + "/journal"
			store, err := journal.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { store.Close() })
			s, _ := NewInspector(&fakeSecrets{}, Options{Journal: store})
			s.rootCAs = roots
			plan, err := s.PlanMoves(context.Background(), a, []mail.MoveItem{{Reference: mail.Reference{AccountID: a.ID, Folder: "INBOX", UIDValidity: 7, UID: 2}, Destination: "Archive"}})
			if err != nil {
				t.Fatal(err)
			}
			peer.checkpoint = func(phase string) {
				r, err := store.Get(a.ID, plan.PlanID)
				var out mail.MovesResult
				if err != nil || r.State != "running" || json.Unmarshal(r.Result, &out) != nil || len(out.Items) != 1 || out.Items[0].Status != "uncertain" || out.Items[0].Code != phase {
					t.Errorf("missing checkpoint before %s: %+v %v", phase, r, err)
					return
				}
				if phase != "copy_not_verified" && (out.Items[0].Destination == nil || out.Items[0].Destination.UID != 22) {
					t.Errorf("deleting without durable mapping: %+v", out)
				}
			}
			out, err := s.ApplyMoves(context.Background(), a, plan.PlanID)
			if err != nil {
				t.Fatal(err)
			}
			want := "uncertain"
			if mode == "normal" || mode == "already-deleted" {
				want = "succeeded"
			}
			if mode == "no-deleted" {
				want = "failed"
			}
			if len(out.Items) != 1 || out.Items[0].Status != want {
				t.Fatalf("%+v", out)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			store, err = journal.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			secrets := &fakeSecrets{}
			s, _ = NewInspector(secrets, Options{Journal: store})
			again, err := s.ApplyMoves(context.Background(), a, plan.PlanID)
			if err != nil || again.Items[0].Status != want || secrets.calls.Load() != 0 {
				t.Fatalf("replay: %+v %v", again, err)
			}
			if mode == "drop-expunge" || mode == "drop-store" || mode == "drop-copy" {
				s.rootCAs = roots
				observed, err := s.ReconcileMoves(context.Background(), a, plan.PlanID)
				state := "unresolved"
				if mode == "drop-expunge" {
					state = "moved"
				}
				if mode == "drop-store" {
					state = "copy_present"
				}
				if err != nil || len(observed.Items) != 1 || observed.Items[0].State != state {
					t.Fatalf("reconciliation: %+v %v", observed, err)
				}
			}
			peer.mu.Lock()
			defer peer.mu.Unlock()
			copies, stores, expunges := 1, 0, 0
			switch mode {
			case "normal", "drop-expunge", "ignore-expunge":
				stores, expunges = 1, 1
			case "drop-store", "ignore-store", "lost-uidplus-after-store":
				stores = 1
			case "already-deleted":
				expunges = 1
			case "no-deleted":
				copies = 0
			}
			if peer.copies != copies || peer.stores != stores || peer.expunges != expunges || !peer.unrelatedDeleted {
				t.Fatalf("writes=%d/%d/%d unrelated=%v", peer.copies, peer.stores, peer.expunges, peer.unrelatedDeleted)
			}
		})
	}
}
