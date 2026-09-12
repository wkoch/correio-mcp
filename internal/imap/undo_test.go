package imap

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wkoch/correio-mcp/internal/journal"
	"github.com/wkoch/correio-mcp/internal/mail"
)

func TestUndoMovesConditionalAndDurable(t *testing.T) {
	for _, mode := range []string{"normal", "drop", "uidplus", "uidplus-drop", "partial", "no_result", "wrong_account", "planned", "source_present", "stale_source", "stale_destination", "missing", "deleted", "no_mapping", "uncertain"} {
		t.Run(mode, func(t *testing.T) {
			var writes atomic.Int32
			var check func()
			a, roots := localServer(t, func(c net.Conn) {
				io.WriteString(c, "* OK ready\r\n")
				r := bufio.NewReader(c)
				folder := ""
				moved := false
				copied, deleted := false, false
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
						if strings.HasPrefix(mode, "uidplus") {
							caps = "IMAP4rev1 UIDPLUS"
						}
						fmt.Fprintf(c, "* CAPABILITY %s\r\n%s OK done\r\n", caps, tag)
					case "LOGIN":
						fmt.Fprintf(c, "%s OK done\r\n", tag)
					case "SELECT", "EXAMINE":
						folder = strings.Trim(v[2], "\"")
						validity := 7
						if folder == "Archive" {
							validity = 8
						}
						if mode == "stale_source" && folder == "INBOX" || mode == "stale_destination" && folder == "Archive" {
							validity = 99
						}
						fmt.Fprintf(c, "* 2 EXISTS\r\n* OK [PERMANENTFLAGS (\\Deleted)] flags\r\n* OK [UIDVALIDITY %d] valid\r\n%s OK done\r\n", validity, tag)
					case "UID":
						if v[2] == "FETCH" {
							present := folder == "Archive" && v[3] == "22" && !moved && mode != "missing" || folder == "INBOX" && (v[3] == "2" && mode == "source_present" || v[3] == "33" && (moved || copied))
							flags := ""
							if mode == "deleted" || deleted && folder == "Archive" {
								flags = "\\Deleted"
							}
							if present {
								fmt.Fprintf(c, "* 1 FETCH (UID %s FLAGS (%s))\r\n", v[3], flags)
							}
							fmt.Fprintf(c, "%s OK done\r\n", tag)
						} else if strings.HasPrefix(mode, "uidplus") && v[2] == "COPY" && folder == "Archive" && v[3] == "22" && strings.Trim(v[4], "\"") == "INBOX" {
							check()
							writes.Add(1)
							copied = true
							fmt.Fprintf(c, "%s OK [COPYUID 7 22 33] copied\r\n", tag)
						} else if strings.HasPrefix(mode, "uidplus") && v[2] == "STORE" && folder == "Archive" && v[3] == "22" && strings.Contains(line, "+FLAGS.SILENT (\\Deleted)") && copied {
							check()
							deleted = true
							fmt.Fprintf(c, "%s OK done\r\n", tag)
						} else if strings.HasPrefix(mode, "uidplus") && v[2] == "EXPUNGE" && folder == "Archive" && v[3] == "22" && deleted {
							check()
							moved = true
							if mode == "uidplus-drop" {
								return
							}
							fmt.Fprintf(c, "* 1 EXPUNGE\r\n%s OK done\r\n", tag)
						} else if v[2] == "MOVE" && folder == "Archive" && v[3] == "22" && strings.Trim(v[4], "\"") == "INBOX" {
							check()
							writes.Add(1)
							moved = true
							if mode == "drop" {
								return
							}
							fmt.Fprintf(c, "* OK [COPYUID 7 22 33] copied\r\n* 1 EXPUNGE\r\n%s OK done\r\n", tag)
						} else {
							t.Errorf("unsafe command: %s", line)
							return
						}
					case "LOGOUT":
						fmt.Fprintf(c, "* BYE done\r\n%s OK done\r\n", tag)
						return
					default:
						t.Errorf("unsafe command: %s", line)
						return
					}
				}
			})
			dir := t.TempDir() + "/journal"
			store, err := journal.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { store.Close() }()
			s, _ := NewInspector(&fakeSecrets{}, Options{Journal: store})
			s.rootCAs = roots
			ref := mail.Reference{AccountID: a.ID, Folder: "INBOX", UIDValidity: 7, UID: 2}
			items := []mail.MoveItem{{Reference: ref, Destination: "Archive"}}
			if mode == "partial" {
				other := ref
				other.UID = 3
				items = append(items, mail.MoveItem{Reference: other, Destination: "Archive"})
			}
			plan, err := s.PlanMoves(context.Background(), a, items)
			if err != nil {
				t.Fatal(err)
			}
			dest := &mail.Reference{AccountID: a.ID, Folder: "Archive", UIDValidity: 8, UID: 22}
			if mode == "wrong_account" {
				dest.AccountID = "other"
			}
			if mode == "no_mapping" {
				dest = nil
			}
			status := "succeeded"
			if mode == "uncertain" {
				status = "uncertain"
			}
			previous := []mail.MoveResult{{Reference: ref, Destination: dest, Status: status}}
			if mode == "partial" {
				previous = append(previous, mail.MoveResult{Reference: items[1].Reference, Status: "uncertain"})
			}
			raw, _ := json.Marshal(mail.MovesResult{OperationID: plan.PlanID, Items: previous})
			if mode == "no_result" {
				raw = nil
			}
			if mode == "planned" {
				if _, err := s.UndoMoves(context.Background(), a, plan.PlanID); !errors.Is(err, mail.ErrInvalidWrite) {
					t.Fatal(err)
				}
				return
			}
			before, err := store.Apply(context.Background(), a.ID, plan.PlanID, func(journal.Record) journal.Outcome { return journal.Outcome{State: status, Result: raw} })
			if err != nil {
				t.Fatal(err)
			}
			check = func() {
				rec, err := store.Get(a.ID, undoOperationID(plan.PlanID))
				var checkpoint mail.MovesResult
				if err != nil || rec.State != "running" || json.Unmarshal(rec.Result, &checkpoint) != nil || checkpoint.Items[0].Status != "uncertain" {
					t.Error("undo before durable checkpoint")
				}
			}
			changed := a
			changed.Username = "different"
			if _, err := s.UndoMoves(context.Background(), changed, plan.PlanID); !errors.Is(err, journal.ErrConflict) {
				t.Fatal(err)
			}
			got, err := s.UndoMoves(context.Background(), a, plan.PlanID)
			if mode == "wrong_account" {
				if !errors.Is(err, journal.ErrStorage) {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := "failed"
			count := int32(0)
			if mode == "normal" || mode == "uidplus" || mode == "partial" {
				want = "succeeded"
				count = 1
			}
			if mode == "drop" || mode == "uidplus-drop" {
				want = "uncertain"
				count = 1
			}
			if len(got.Items) != len(items) || got.Items[0].Status != want || writes.Load() != count {
				t.Fatalf("%+v writes=%d", got, writes.Load())
			}
			if (mode == "normal" || mode == "uidplus") && (got.Items[0].Destination == nil || got.Items[0].Destination.UID != 33 || got.Items[0].Destination.UIDValidity != 7) {
				t.Fatalf("bad restored reference: %+v", got)
			}
			if mode == "partial" && (got.Items[1].Status != "failed" || got.Items[1].Code != "move_not_confirmed") {
				t.Fatalf("partial: %+v", got)
			}
			after, _ := store.Get(a.ID, plan.PlanID)
			if !reflect.DeepEqual(before, after) {
				t.Fatal("original journal changed")
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			store, err = journal.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			secrets := &fakeSecrets{}
			replay, _ := NewInspector(secrets, Options{Journal: store})
			again, err := replay.UndoMoves(context.Background(), a, plan.PlanID)
			if err != nil || !reflect.DeepEqual(got, again) || secrets.calls.Load() != 0 || writes.Load() != count {
				t.Fatalf("replay: %+v %v", again, err)
			}
		})
	}
}
