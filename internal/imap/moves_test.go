package imap

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/wkoch/correio-mcp/internal/journal"
	"github.com/wkoch/correio-mcp/internal/mail"
)

// UID 9 represents an unrelated message already marked Deleted. Any command
// other than the scoped native MOVE fails the test before it could remove it.
type movePeer struct {
	mu         sync.Mutex
	mode       string
	moves      int
	moved      bool
	beforeMove func()
}

func (p *movePeer) serve(t *testing.T, c net.Conn) {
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
			caps := "IMAP4rev1 MOVE UIDPLUS"
			if p.mode == "unsupported" {
				caps = "IMAP4rev1 UIDPLUS"
			}
			if p.mode == "no-extensions" {
				caps = "IMAP4rev1"
			}
			if p.mode == "rev2" {
				caps = "IMAP4rev2"
			}
			fmt.Fprintf(c, "* CAPABILITY %s\r\n%s OK done\r\n", caps, tag)
		case "LOGIN":
			fmt.Fprintf(c, "%s OK done\r\n", tag)
		case "SELECT", "EXAMINE":
			folder = strings.Trim(v[2], "\"")
			if p.mode == "capability-change" && folder == "INBOX" {
				io.WriteString(c, "* CAPABILITY IMAP4rev1 UIDPLUS\r\n")
			}
			validity := 7
			if folder == "Archive" {
				validity = 8
			}
			if folder == "Archive" && p.moved && p.mode == "destination-changed" {
				validity = 99
			}
			if p.mode == "stale" && folder == "INBOX" {
				validity = 99
			}
			if p.mode == "no-destination" && folder == "Archive" {
				fmt.Fprintf(c, "%s NO absent\r\n", tag)
				continue
			}
			fmt.Fprintf(c, "* 2 EXISTS\r\n* OK [UIDVALIDITY %d] valid\r\n%s OK [READ-WRITE] done\r\n", validity, tag)
		case "UID":
			if v[2] == "FETCH" {
				found := folder == "INBOX" && v[3] == "2" && !p.moved && p.mode != "missing"
				found = found || folder == "Archive" && v[3] == "22" && p.moved
				if folder == "Archive" && p.mode == "destination-missing" {
					found = false
				}
				if found {
					fmt.Fprintf(c, "* 1 FETCH (UID %s FLAGS ())\r\n", v[3])
				}
				fmt.Fprintf(c, "%s OK done\r\n", tag)
			} else if v[2] == "MOVE" && v[3] == "2" && strings.Trim(v[4], "\"") == "Archive" {
				if p.beforeMove != nil {
					p.beforeMove()
				}
				p.moves++
				p.moved = true
				if p.mode == "drop" {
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
				fmt.Fprintf(c, "* OK [COPYUID 8 %d 22] copied\r\n* 1 EXPUNGE\r\n%s OK done\r\n", source, tag)
			} else {
				t.Errorf("unsafe command: %s", line)
				return
			}
		case "LOGOUT":
			fmt.Fprintf(c, "* BYE done\r\n%s OK done\r\n", tag)
			return
		default:
			t.Errorf("unexpected/unsafe command: %s", line)
			return
		}
	}
}

func TestNativeMovesAndDurableReplay(t *testing.T) {
	for _, mode := range []string{"normal", "drop", "no-mapping", "bad-mapping", "stale", "missing", "no-destination", "unsupported", "rev2", "no-extensions", "destination-changed", "destination-missing", "capability-change"} {
		t.Run(mode, func(t *testing.T) {
			p := &movePeer{mode: mode}
			a, roots := localServer(t, func(c net.Conn) { p.serve(t, c) })
			dir := t.TempDir() + "/journal"
			store, err := journal.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { store.Close() })
			opts := Options{Journal: store}
			s, err := NewInspector(&fakeSecrets{}, opts)
			if err != nil {
				t.Fatal(err)
			}
			s.rootCAs = roots
			plan, err := s.PlanMoves(context.Background(), a, []mail.MoveItem{{Reference: mail.Reference{AccountID: a.ID, Folder: "INBOX", UIDValidity: 7, UID: 2}, Destination: "Archive"}})
			if err != nil {
				t.Fatal(err)
			}
			changed := a
			changed.Username = "different"
			if _, err := s.ApplyMoves(context.Background(), changed, plan.PlanID); !errors.Is(err, journal.ErrConflict) {
				t.Fatalf("profile changed: %v", err)
			}
			p.beforeMove = func() {
				r, err := store.Get(a.ID, plan.PlanID)
				var checkpoint mail.MovesResult
				if err != nil || r.State != "running" || json.Unmarshal(r.Result, &checkpoint) != nil || len(checkpoint.Items) != 1 || checkpoint.Items[0].Status != "uncertain" {
					t.Errorf("MOVE before durable intent: %+v %v", r, err)
				}
			}
			got, err := s.ApplyMoves(context.Background(), a, plan.PlanID)
			if err != nil {
				t.Fatal(err)
			}
			want, count := "failed", 0
			switch mode {
			case "normal":
				want, count = "succeeded", 1
			case "drop", "no-mapping", "bad-mapping", "destination-changed", "destination-missing":
				want, count = "uncertain", 1
			}
			if len(got.Items) != 1 || got.Items[0].Status != want {
				t.Fatalf("%+v", got)
			}
			if mode == "normal" && (got.Items[0].Destination == nil || got.Items[0].Destination.UID != 22 || got.Items[0].Destination.UIDValidity != 8) {
				t.Fatalf("destination: %+v", got)
			}
			// Reopen the journal from disk; replay must not contact IMAP or credentials.
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			store, err = journal.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			opts.Journal = store
			secrets := &fakeSecrets{}
			replay, _ := NewInspector(secrets, opts)
			again, err := replay.ApplyMoves(context.Background(), a, plan.PlanID)
			if err != nil || again.Items[0].Status != want || secrets.calls.Load() != 0 {
				t.Fatalf("replay: %+v %v", again, err)
			}
			p.mu.Lock()
			defer p.mu.Unlock()
			if p.moves != count {
				t.Fatalf("moves=%d want=%d", p.moves, count)
			}
		})
	}
}

func TestMovePartialBatch(t *testing.T) {
	p := &movePeer{}
	a, roots := localServer(t, func(c net.Conn) { p.serve(t, c) })
	s, _ := NewInspector(&fakeSecrets{}, writeOptions(t))
	s.rootCAs = roots
	items := []mail.MoveItem{
		{Reference: mail.Reference{AccountID: a.ID, Folder: "INBOX", UIDValidity: 7, UID: 2}, Destination: "Archive"},
		{Reference: mail.Reference{AccountID: a.ID, Folder: "INBOX", UIDValidity: 7, UID: 3}, Destination: "Archive"},
	}
	plan, err := s.PlanMoves(context.Background(), a, items)
	if err != nil {
		t.Fatal(err)
	}
	out, err := s.ApplyMoves(context.Background(), a, plan.PlanID)
	if err != nil || len(out.Items) != 2 || out.Items[0].Status != "succeeded" || out.Items[1].Code != "message_not_found" {
		t.Fatalf("%+v %v", out, err)
	}
	status, err := s.OperationStatus(context.Background(), a, plan.PlanID)
	if err != nil || status.State != "failed" {
		t.Fatalf("%+v %v", status, err)
	}
}
