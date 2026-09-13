package imap

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wkoch/correio-mcp/internal/journal"
	"github.com/wkoch/correio-mcp/internal/mail"
)

const originalHeaders = "From: Other <other@example.org>\r\nTo: mail@example.test\r\nCc: cc@example.org\r\nSubject: =?utf-8?q?Reuni=C3=A3o?=\r\nMessage-ID: <original@example.org>\r\nReferences: <root@example.org>\r\n\r\n"

type draftTestServer struct {
	mu        sync.Mutex
	mode      string
	raw       string
	messages  map[int]string
	appends   int
	draftFlag bool
	modseq    int
}

func (s *draftTestServer) serve(t *testing.T, c net.Conn) {
	io.WriteString(c, "* OK [CAPABILITY IMAP4rev1 UIDPLUS SPECIAL-USE ACL CONDSTORE] ready\r\n")
	r := bufio.NewReader(c)
	literal := func(tag, section, raw string, uid int) {
		fmt.Fprintf(c, "* 1 FETCH (UID %d BODY[%s]<0> {%d}\r\n%s)\r\n%s OK done\r\n", uid, section, len(raw), raw, tag)
	}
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
		s.mu.Lock()
		mode := s.mode
		raw := s.raw
		msgs := map[int]string{}
		for k, v := range s.messages {
			msgs[k] = v
		}
		flag := s.draftFlag
		modseq := s.modseq
		appended := s.appends
		s.mu.Unlock()
		switch p[1] {
		case "LOGIN":
			fmt.Fprintf(c, "%s OK done\r\n", tag)
		case "CAPABILITY":
			fmt.Fprintf(c, "* CAPABILITY IMAP4rev1 UIDPLUS SPECIAL-USE ACL CONDSTORE\r\n%s OK done\r\n", tag)
		case "LIST":
			fmt.Fprint(c, "* LIST (\\Drafts) \"/\" \"INBOX/Drafts\"\r\n")
			if mode == "ambiguous" {
				fmt.Fprint(c, "* LIST (\\Drafts) \"/\" \"INBOX/Rascunhos\"\r\n")
			}
			fmt.Fprintf(c, "%s OK done\r\n", tag)
		case "MYRIGHTS":
			rights := "lriw"
			if mode == "denied" {
				rights = "lr"
			}
			fmt.Fprintf(c, "* MYRIGHTS \"INBOX/Drafts\" %s\r\n%s OK done\r\n", rights, tag)
		case "EXAMINE":
			validity := 7
			if mode == "stale" {
				validity = 8
			}
			fmt.Fprintf(c, "* 1 EXISTS\r\n* OK [UIDVALIDITY %d] valid\r\n* OK [PERMANENTFLAGS (\\Draft)] flags\r\n* OK [HIGHESTMODSEQ 9] seq\r\n%s OK [READ-ONLY] done\r\n", validity, tag)
		case "APPEND":
			s.mu.Lock()
			s.appends++
			s.mu.Unlock()
			if !strings.Contains(line, `(\Draft)`) {
				t.Error("APPEND lacks Draft flag")
				return
			}
			if mode == "before" || mode == "timeout-before" {
				if mode == "timeout-before" {
					time.Sleep(150 * time.Millisecond)
				}
				return
			}
			sizeText := p[len(p)-1]
			sizeText = strings.Trim(sizeText, "{}\r\n")
			size, e := strconv.Atoi(sizeText)
			if e != nil {
				t.Error(e)
				return
			}
			io.WriteString(c, "+ ready\r\n")
			data := make([]byte, size)
			if _, e = io.ReadFull(r, data); e != nil {
				return
			}
			r.ReadString('\n')
			s.mu.Lock()
			s.raw = string(data)
			if s.messages == nil {
				s.messages = map[int]string{}
			}
			appendedUID := s.appends + 2
			s.messages[appendedUID] = string(data)
			s.draftFlag = true
			s.modseq = 9
			s.mu.Unlock()
			if mode == "after" || mode == "timeout-after" {
				if mode == "timeout-after" {
					time.Sleep(150 * time.Millisecond)
				}
				return
			}
			if mode == "no-appenduid" || mode == "multiple" {
				fmt.Fprintf(c, "%s OK appended\r\n", tag)
			} else if mode == "bad-appenduid" {
				fmt.Fprintf(c, "%s OK [APPENDUID 8 3] appended\r\n", tag)
			} else {
				fmt.Fprintf(c, "%s OK [APPENDUID 7 %d] appended\r\n", tag, appendedUID)
			}
		case "UID":
			if p[2] == "SEARCH" {
				ids := ""
				for uid, content := range msgs {
					for _, word := range strings.Fields(line) {
						if strings.Contains(word, "@correio-mcp.invalid") && strings.Contains(content, strings.Trim(word, "\"\r\n")) {
							ids += " " + strconv.Itoa(uid)
						}
					}
				}
				if mode == "multiple" {
					ids = " 3 4"
				}
				fmt.Fprintf(c, "* SEARCH%s\r\n%s OK done\r\n", ids, tag)
				continue
			}
			if p[2] != "FETCH" {
				t.Errorf("unexpected mutation: %s", p[2])
				return
			}
			uid, _ := strconv.Atoi(p[3])
			if uid >= 3 {
				raw = msgs[uid]
				if mode == "edit-during-update" && appended > 1 && uid == 3 {
					raw += "Edited manually"
				}
			}
			if mode == "missing" || (uid == 3 && raw == "") {
				fmt.Fprintf(c, "%s OK done\r\n", tag)
				continue
			}
			if strings.Contains(line, "BODYSTRUCTURE") {
				fmt.Fprintf(c, "* 1 FETCH (UID 2 FLAGS () ENVELOPE (NIL \"=?utf-8?q?Reuni=C3=A3o?=\" ((NIL NIL \"other\" \"example.org\")) NIL NIL ((NIL NIL \"mail\" \"example.test\")) ((NIL NIL \"cc\" \"example.org\")) NIL NIL \"<original@example.org>\") BODYSTRUCTURE (\"TEXT\" \"PLAIN\" (\"CHARSET\" \"UTF-8\") NIL NIL \"8BIT\" 3 1 NIL NIL NIL NIL))\r\n%s OK done\r\n", tag)
			} else if strings.Contains(line, "BODY.PEEK[HEADER]") {
				literal(tag, "HEADER", originalHeaders, 2)
			} else if strings.Contains(line, "BODY.PEEK[1]") {
				literal(tag, "1", "Oi!", 2)
			} else if strings.Contains(line, "BODY.PEEK[]") {
				if mode == "tamper" {
					raw = strings.ReplaceAll(raw, "Ol=C3=A1", "Adeus")
				}
				literal(tag, "", raw, uid)
			} else if strings.Contains(line, "FLAGS") {
				flags := ""
				if flag {
					flags = `\Draft`
				}
				fmt.Fprintf(c, "* 1 FETCH (UID %d FLAGS (%s) MODSEQ (%d))\r\n%s OK done\r\n", uid, flags, modseq, tag)
			} else {
				t.Error("unsafe FETCH")
				return
			}
		case "LOGOUT":
			fmt.Fprintf(c, "* BYE done\r\n%s OK done\r\n", tag)
			return
		default:
			t.Errorf("unexpected command %s", p[1])
			return
		}
	}
}
func TestDraftAppendReplayReconcileAndRestart(t *testing.T) {
	for _, mode := range []string{"normal", "before", "after", "timeout-before", "timeout-after", "no-appenduid", "multiple", "bad-appenduid", "tamper"} {
		t.Run(mode, func(t *testing.T) {
			server := &draftTestServer{mode: mode}
			a, roots := localServer(t, func(c net.Conn) { server.serve(t, c) })
			dir := filepath.Join(t.TempDir(), "private")
			j, e := journal.Open(dir)
			if e != nil {
				t.Fatal(e)
			}
			s, _ := NewInspector(&fakeSecrets{}, Options{Journal: j})
			s.rootCAs = roots
			p, e := s.PlanDraft(context.Background(), a, mail.DraftRequest{Original: mail.Reference{AccountID: a.ID, Folder: "INBOX", UIDValidity: 7, UID: 2}, Mode: "reply_all", Sender: a.Email, Body: "Olá, reunião amanhã.\nAbraços!"})
			if e != nil || len(p.Blockers) > 0 {
				t.Fatalf("plan: %+v %v", p, e)
			}
			server.mu.Lock()
			if server.appends != 0 {
				t.Fatal("plan mutated")
			}
			server.mu.Unlock()
			if strings.HasPrefix(mode, "timeout") {
				s.timeout = 50 * time.Millisecond
			}
			out, e := s.ApplyDraft(context.Background(), a, p.PlanID, p.ContentHash)
			if e != nil {
				t.Fatal(e)
			}
			success := mode == "normal" || mode == "no-appenduid"
			if (out.State == "succeeded") != success {
				t.Fatalf("apply: %+v", out)
			}
			if success && (out.Draft == nil || out.Draft.Body != p.Body || out.Draft.ModSeq != 9) {
				t.Fatalf("not verified: %+v", out)
			}
			if _, e = s.ApplyDraft(context.Background(), a, p.PlanID, "wrong"); !errors.Is(e, journal.ErrConflict) {
				t.Fatal("divergent hash accepted", e)
			}
			j.Close()
			j, e = journal.Open(dir)
			if e != nil {
				t.Fatal(e)
			}
			defer j.Close()
			s = s.WithJournal(j)
			s.timeout = 2 * time.Second
			var wg sync.WaitGroup
			for i := 0; i < 4; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					v, e := s.ApplyDraft(context.Background(), a, p.PlanID, p.ContentHash)
					if e != nil || v.State != out.State {
						t.Errorf("replay: %+v %v", v, e)
					}
				}()
			}
			wg.Wait()
			server.mu.Lock()
			n := server.appends
			server.mu.Unlock()
			if n != 1 {
				t.Fatalf("duplicate APPEND: %d", n)
			}
			rec, e := s.ReconcileDraft(context.Background(), a, p.PlanID)
			if e != nil {
				t.Fatal(e)
			}
			recSuccess := mode != "before" && mode != "timeout-before" && mode != "multiple" && mode != "tamper"
			if (rec.State == "succeeded") != recSuccess {
				t.Fatalf("reconcile: %+v", rec)
			}
			historical, _ := j.Get(a.ID, p.PlanID)
			if historical.State != out.State {
				t.Fatal("reconcile mutated journal")
			}
		})
	}
}
func TestDraftFolderAndOriginalPreflight(t *testing.T) {
	for _, mode := range []string{"ambiguous", "denied", "stale", "missing"} {
		t.Run(mode, func(t *testing.T) {
			server := &draftTestServer{mode: mode}
			a, roots := localServer(t, func(c net.Conn) { server.serve(t, c) })
			j, _ := journal.Open(filepath.Join(t.TempDir(), "private"))
			defer j.Close()
			s, _ := NewInspector(&fakeSecrets{}, Options{Journal: j})
			s.rootCAs = roots
			if mode == "ambiguous" || mode == "denied" {
				settings, e := s.DraftSettings(context.Background(), a, "")
				if e != nil || len(settings.Blockers) == 0 {
					t.Fatalf("%+v %v", settings, e)
				}
				if mode == "ambiguous" {
					if len(settings.Candidates) != 2 {
						t.Fatal(settings)
					}
					settings, e = s.DraftSettings(context.Background(), a, "INBOX/Drafts")
					if e != nil || len(settings.Blockers) != 0 {
						t.Fatal(settings, e)
					}
				}
			} else {
				_, e := s.PlanDraft(context.Background(), a, mail.DraftRequest{Original: mail.Reference{AccountID: a.ID, Folder: "INBOX", UIDValidity: 7, UID: 2}, Mode: "reply", Sender: a.Email})
				if e == nil {
					t.Fatal("stale/missing accepted")
				}
			}
			if server.appends != 0 {
				t.Fatal("unsafe append")
			}
		})
	}
}
func TestDraftUpdateConflictAndSafeLimitation(t *testing.T) {
	server := &draftTestServer{}
	a, roots := localServer(t, func(c net.Conn) { server.serve(t, c) })
	j, _ := journal.Open(filepath.Join(t.TempDir(), "private"))
	defer j.Close()
	s, _ := NewInspector(&fakeSecrets{}, Options{Journal: j})
	s.rootCAs = roots
	q := mail.DraftRequest{Original: mail.Reference{AccountID: a.ID, Folder: "INBOX", UIDValidity: 7, UID: 2}, Mode: "reply", Sender: a.Email, Body: "Olá"}
	p, e := s.PlanDraft(context.Background(), a, q)
	if e != nil {
		t.Fatal(e)
	}
	out, e := s.ApplyDraft(context.Background(), a, p.PlanID, p.ContentHash)
	if e != nil || out.Draft == nil {
		t.Fatal(out, e)
	}
	q.Previous = &out.Draft.Reference
	q.ExpectedVersion = out.Draft.Version
	q.Body = "Nova revisão"
	for _, changed := range []bool{false, true} {
		p, e = s.PlanDraft(context.Background(), a, q)
		if e != nil {
			t.Fatal(e)
		}
		if changed {
			server.mu.Lock()
			server.draftFlag = false
			server.modseq++
			server.mu.Unlock()
		}
		updated, e := s.ApplyDraft(context.Background(), a, p.PlanID, p.ContentHash)
		if e != nil {
			t.Fatal(e)
		}
		want := "automatic_removal_unavailable_previous_retained"
		if changed {
			want = "draft_conflict"
		}
		if updated.Limitation != want || updated.Current == nil {
			t.Fatalf("%+v", updated)
		}
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if server.appends != 2 {
		t.Fatal("replacement append count")
	}
}

func TestConcurrentFreshDraftApply(t *testing.T) {
	server := &draftTestServer{}
	a, roots := localServer(t, func(c net.Conn) { server.serve(t, c) })
	j, e := journal.Open(filepath.Join(t.TempDir(), "private"))
	if e != nil {
		t.Fatal(e)
	}
	defer j.Close()
	s, _ := NewInspector(&fakeSecrets{}, Options{Journal: j})
	s.rootCAs = roots
	p, e := s.PlanDraft(context.Background(), a, mail.DraftRequest{Original: mail.Reference{AccountID: a.ID, Folder: "INBOX", UIDValidity: 7, UID: 2}, Mode: "reply", Sender: a.Email, Body: "Olá"})
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, e := s.ApplyDraft(context.Background(), a, p.PlanID, p.ContentHash)
			if e != nil || v.State != "succeeded" {
				t.Errorf("%+v %v", v, e)
			}
		}()
	}
	wg.Wait()
	server.mu.Lock()
	defer server.mu.Unlock()
	if server.appends != 1 {
		t.Fatal("duplicate write")
	}
}
func TestDraftRevisionInterruptedPreservesBoth(t *testing.T) {
	for _, mode := range []string{"after", "before", "edit-during-update"} {
		t.Run(mode, func(t *testing.T) {
			server := &draftTestServer{}
			a, roots := localServer(t, func(c net.Conn) { server.serve(t, c) })
			j, e := journal.Open(filepath.Join(t.TempDir(), "private"))
			if e != nil {
				t.Fatal(e)
			}
			defer j.Close()
			s, _ := NewInspector(&fakeSecrets{}, Options{Journal: j})
			s.rootCAs = roots
			q := mail.DraftRequest{Original: mail.Reference{AccountID: a.ID, Folder: "INBOX", UIDValidity: 7, UID: 2}, Mode: "reply", Sender: a.Email, Body: "Olá"}
			p, e := s.PlanDraft(context.Background(), a, q)
			if e != nil {
				t.Fatal(e)
			}
			first, e := s.ApplyDraft(context.Background(), a, p.PlanID, p.ContentHash)
			if e != nil || first.Draft == nil {
				t.Fatal(first, e)
			}
			q.Previous = &first.Draft.Reference
			q.ExpectedVersion = first.Draft.Version
			q.Body = "Revisão"
			p, e = s.PlanDraft(context.Background(), a, q)
			if e != nil {
				t.Fatal(e)
			}
			server.mu.Lock()
			server.mode = mode
			old := server.messages[3]
			server.mu.Unlock()
			revised, e := s.ApplyDraft(context.Background(), a, p.PlanID, p.ContentHash)
			if e != nil || revised.State != "uncertain" {
				t.Fatal(revised, e)
			}
			server.mu.Lock()
			if server.messages[3] != old {
				t.Fatal("old draft overwritten")
			}
			server.mu.Unlock()
			rec, e := s.ReconcileDraft(context.Background(), a, p.PlanID)
			if e != nil {
				t.Fatal(e)
			}
			if (rec.State == "succeeded") != (mode == "after") {
				t.Fatal(rec)
			}
			again, e := s.ApplyDraft(context.Background(), a, p.PlanID, p.ContentHash)
			if e != nil || again.State != "uncertain" {
				t.Fatal(again, e)
			}
			server.mu.Lock()
			if server.appends != 2 {
				t.Fatal("repeated revision")
			}
			server.mu.Unlock()
		})
	}
}
