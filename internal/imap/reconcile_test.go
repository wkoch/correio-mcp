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
	"testing"

	"github.com/wkoch/correio-mcp/internal/journal"
	"github.com/wkoch/correio-mcp/internal/mail"
)

func TestReconcileMovesWithoutWrites(t *testing.T) {
	for _, mode := range []string{"moved", "copy_present", "source_only", "missing", "no_mapping", "no_result", "wrong_account", "stale_source", "stale_destination", "unavailable"} {
		t.Run(mode, func(t *testing.T) {
			a, roots := localServer(t, func(c net.Conn) {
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
						fmt.Fprintf(c, "* CAPABILITY IMAP4rev1\r\n%s OK done\r\n", tag)
					case "LOGIN":
						fmt.Fprintf(c, "%s OK done\r\n", tag)
					case "EXAMINE":
						folder = strings.Trim(v[2], "\"")
						validity := 7
						if folder == "Archive" {
							validity = 8
						}
						if mode == "unavailable" {
							fmt.Fprintf(c, "%s NO unavailable\r\n", tag)
							continue
						}
						if mode == "stale_source" && folder == "INBOX" || mode == "stale_destination" && folder == "Archive" {
							validity = 99
						}
						fmt.Fprintf(c, "* 2 EXISTS\r\n* OK [UIDVALIDITY %d] valid\r\n%s OK done\r\n", validity, tag)
					case "UID":
						if v[2] != "FETCH" || (folder == "INBOX" && v[3] != "2") || (folder == "Archive" && v[3] != "22") {
							t.Errorf("unsafe command %s", line)
							return
						}
						present := folder == "INBOX" && (mode == "copy_present" || mode == "source_only") || folder == "Archive" && (mode == "moved" || mode == "copy_present")
						if present {
							fmt.Fprintf(c, "* 1 FETCH (UID %s FLAGS (\\Deleted))\r\n", v[3])
						}
						fmt.Fprintf(c, "%s OK done\r\n", tag)
					case "LOGOUT":
						fmt.Fprintf(c, "* BYE done\r\n%s OK done\r\n", tag)
						return
					default:
						t.Errorf("reconciliation attempted mutation: %s", line)
						return
					}
				}
			})
			opts := writeOptions(t)
			s, _ := NewInspector(&fakeSecrets{}, opts)
			s.rootCAs = roots
			ref := mail.Reference{AccountID: a.ID, Folder: "INBOX", UIDValidity: 7, UID: 2}
			plan, err := s.PlanMoves(context.Background(), a, []mail.MoveItem{{Reference: ref, Destination: "Archive"}})
			if err != nil {
				t.Fatal(err)
			}
			dest := &mail.Reference{AccountID: a.ID, Folder: "Archive", UIDValidity: 8, UID: 22}
			if mode == "no_mapping" {
				dest = nil
			}
			if mode == "wrong_account" {
				dest.AccountID = "other"
			}
			raw, _ := json.Marshal(mail.MovesResult{OperationID: plan.PlanID, Items: []mail.MoveResult{{Reference: ref, Destination: dest, Status: "uncertain"}}})
			if mode == "no_result" {
				raw = nil
			}
			_, err = opts.Journal.Apply(context.Background(), a.ID, plan.PlanID, func(journal.Record) journal.Outcome { return journal.Outcome{State: "uncertain", Result: raw} })
			if err != nil {
				t.Fatal(err)
			}
			before, _ := opts.Journal.Get(a.ID, plan.PlanID)
			changed := a
			changed.Username = "different"
			if _, err := s.ReconcileMoves(context.Background(), changed, plan.PlanID); !errors.Is(err, journal.ErrConflict) {
				t.Fatal(err)
			}
			got, err := s.ReconcileMoves(context.Background(), a, plan.PlanID)
			if mode == "wrong_account" {
				if !errors.Is(err, journal.ErrStorage) {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := mode
			if mode == "no_mapping" || mode == "no_result" || strings.HasPrefix(mode, "stale_") || mode == "unavailable" {
				want = "unresolved"
			}
			if len(got.Items) != 1 || got.Items[0].State != want || got.CheckedAt.IsZero() {
				t.Fatalf("%+v", got)
			}
			if mode == "copy_present" && !got.Items[0].Source.Deleted {
				t.Fatal("lost Deleted observation")
			}
			after, _ := opts.Journal.Get(a.ID, plan.PlanID)
			if after.State != "uncertain" || !after.UpdatedAt.Equal(before.UpdatedAt) || string(after.Result) != string(before.Result) {
				t.Fatal("reconciliation changed replay journal")
			}
		})
	}
}
