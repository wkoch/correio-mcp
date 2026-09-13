package imap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"

	protocol "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-message"
	mimemail "github.com/emersion/go-message/mail"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/journal"
	model "github.com/wkoch/correio-mcp/internal/mail"
)

const draftWireLimit = 512 << 10

func (s *Inspector) GetDraft(ctx context.Context, a config.Account, ref model.Reference) (model.DraftSnapshot, error) {
	var out model.DraftSnapshot
	if ref.Validate() != nil || ref.AccountID != a.ID {
		return out, ErrDraftInput
	}
	_, err := s.withSession(ctx, a, func(ctx context.Context, c *imapclient.Client) error {
		var e error
		out, e = readDraft(ctx, c, ref)
		return e
	})
	return out, err
}
func readDraft(ctx context.Context, c *imapclient.Client, ref model.Reference) (model.DraftSnapshot, error) {
	out := model.DraftSnapshot{Reference: ref, Untrusted: true, Flags: []string{}}
	cond := c.Caps().Has(protocol.CapCondStore)
	box, e := c.Select(ref.Folder, &protocol.SelectOptions{ReadOnly: true, CondStore: cond}).Wait()
	if e != nil {
		return out, ErrRead
	}
	if box.UIDValidity != ref.UIDValidity {
		return out, ErrStaleReference
	}
	// Bounded full MIME for exact versioning. Never request BODY without PEEK.
	raw, e := fetchText(ctx, c, protocol.UID(ref.UID), &protocol.FetchItemBodySection{Peek: true, Partial: &protocol.SectionPartial{Size: draftWireLimit}}, draftWireLimit)
	if e != nil {
		return out, e
	}
	if len(raw) >= draftWireLimit {
		return out, ErrReadLimit
	}
	cmd := c.Fetch(protocol.UIDSetNum(protocol.UID(ref.UID)), &protocol.FetchOptions{UID: true, Flags: true, ModSeq: cond})
	count := 0
	for msg := cmd.Next(); msg != nil; msg = cmd.Next() {
		b, e := collectMetadata(c, msg)
		if e != nil {
			c.Close()
			return out, e
		}
		if uint32(b.UID) != ref.UID {
			continue
		}
		count++
		if cond && box.HighestModSeq != 0 {
			out.ModSeq = b.ModSeq
		}
		for _, f := range b.Flags {
			out.Flags = append(out.Flags, string(f))
		}
	}
	if e := cmd.Close(); e != nil {
		return out, ErrRead
	}
	if count != 1 {
		return out, ErrMessageNotFound
	}
	sort.Strings(out.Flags)
	out.IsDraft = containsFlag(out.Flags, `\Draft`) && !containsFlag(out.Flags, `\Deleted`)
	out.Version = digest(struct {
		Raw    []byte
		Flags  []string
		ModSeq uint64
	}{raw, out.Flags, out.ModSeq})
	split := bytes.Index(raw, []byte("\r\n\r\n"))
	if split < 0 {
		return out, ErrMIME
	}
	out.Headers = parseReplyHeaders(raw[:split+4], false)
	entity, e := message.Read(bytes.NewReader(raw))
	if e != nil {
		return out, ErrMIME
	}
	h := mimemail.Header{Header: entity.Header}
	out.Subject, e = h.Subject()
	if e != nil {
		return out, ErrMIME
	}
	mt, _, e := entity.Header.ContentType()
	if e != nil {
		return out, ErrMIME
	}
	out.MediaType = mt
	if mt != "text/plain" {
		return out, nil
	}
	body, e := io.ReadAll(io.LimitReader(entity.Body, 65537))
	if e != nil {
		return out, ErrMIME
	}
	if len(body) > 65536 {
		return out, ErrReadLimit
	}
	out.Body = normalizeBody(string(body))
	out.BodyComplete = true
	return out, nil
}
func verifiedDraft(p model.DraftPlan, d model.DraftSnapshot) bool {
	same := func(f model.AddressField, want []string) bool {
		if len(want) == 0 {
			return f.Status == "missing" || (f.Status == "valid" && len(f.Addresses) == 0)
		}
		if f.Status != "valid" || len(f.Addresses) != len(want) {
			return false
		}
		for i, v := range want {
			if !strings.EqualFold(v, f.Addresses[i].Address) {
				return false
			}
		}
		return true
	}
	ids := func(f model.IDField, want []string) bool {
		if len(want) == 0 {
			return f.Status == "missing"
		}
		if f.Status != "valid" || len(f.Values) != len(want) {
			return false
		}
		for i, v := range want {
			if v != f.Values[i] {
				return false
			}
		}
		return true
	}
	return d.IsDraft && d.BodyComplete && d.MediaType == "text/plain" && d.Subject == p.Subject && d.Body == p.Body && same(d.Headers.From, []string{p.Sender}) && same(d.Headers.To, p.To) && same(d.Headers.Cc, p.Cc) && ids(d.Headers.MessageID, []string{p.MessageID}) && ids(d.Headers.InReplyTo, p.InReplyTo) && ids(d.Headers.References, p.References)
}
func (s *Inspector) loadDraft(a config.Account, id string) (journal.Record, draftIntent, error) {
	var intent draftIntent
	if s.journal == nil {
		return journal.Record{}, intent, ErrJournalRequired
	}
	if model.ValidateAccountID(id) != nil {
		return journal.Record{}, intent, ErrDraftInput
	}
	r, e := s.journal.Get(a.ID, id)
	if e != nil {
		return r, intent, e
	}
	if r.Kind != "draft_plan" || json.Unmarshal(r.Intent, &intent) != nil || intent.Plan.AccountID != a.ID || draftHash(intent.Plan) != intent.Plan.ContentHash {
		return r, intent, journal.ErrInvalid
	}
	return r, intent, nil
}
func (s *Inspector) ApplyDraft(ctx context.Context, a config.Account, id, approvedHash string) (model.DraftResult, error) {
	r, intent, e := s.loadDraft(a, id)
	if e != nil {
		return model.DraftResult{}, e
	}
	p := intent.Plan
	if approvedHash != p.ContentHash {
		return model.DraftResult{}, ErrOperationConflict
	}
	r, e = s.journal.Apply(ctx, a.ID, id, func(journal.Record) journal.Outcome {
		out := model.DraftResult{PlanID: id, State: "failed", Stage: "preflight"}
		finish := func() journal.Outcome {
			raw, _ := json.Marshal(out)
			return journal.Outcome{State: out.State, Result: raw}
		}
		checkpoint := func() bool { raw, _ := json.Marshal(out); return s.journal.Checkpoint(a.ID, id, raw) == nil }
		if len(p.Blockers) > 0 {
			out.Limitation = "plan_blocked"
			out.Current = p.Current
			if p.Current != nil {
				out.Limitation = "draft_conflict"
			}
			return finish()
		}
		if intent.AccountHash != digest(a) {
			out.Limitation = "configuration_changed"
			return finish()
		}
		m, e := s.GetMessage(ctx, a, p.Original, intent.ReadLimit)
		if e != nil || digest(m) != intent.OriginalHash {
			out.Limitation = "original_changed_or_unavailable"
			return finish()
		}
		set, e := s.DraftSettings(ctx, a, p.Folder)
		if e != nil || len(set.Blockers) > 0 || set.UIDValidity != p.UIDValidity {
			out.Limitation = "destination_changed_or_unavailable"
			return finish()
		}
		if p.Previous != nil {
			current, e := s.GetDraft(ctx, a, *p.Previous)
			if e != nil {
				out.Limitation = "previous_changed_or_unavailable"
				return finish()
			}
			out.Current = &current
			if !current.IsDraft || current.Version != p.ExpectedVersion {
				out.Limitation = "draft_conflict"
				return finish()
			}
			// A revision is append-only. No version-conditional EXPUNGE exists.
			// Require CONDSTORE evidence, and preserve old message in every case.
			if current.ModSeq == 0 {
				out.Limitation = "safe_replacement_unavailable"
				return finish()
			}

		}
		raw, e := draftMIME(p)
		if e != nil {
			out.Limitation = "mime_failed"
			return finish()
		}
		_, e = s.withSession(ctx, a, func(ctx context.Context, c *imapclient.Client) error {
			box, e := c.Select(p.Folder, &protocol.SelectOptions{ReadOnly: true}).Wait()
			if e != nil {
				return ErrRead
			}
			if box.UIDValidity != p.UIDValidity {
				return ErrStaleReference
			}
			out.State = "uncertain"
			out.Stage = "append_intent"
			if !checkpoint() {
				return journal.ErrStorage
			}
			appendCmd := c.Append(p.Folder, int64(len(raw)), &protocol.AppendOptions{Flags: []protocol.Flag{protocol.FlagDraft}})
			if _, e = appendCmd.Write(raw); e != nil {
				c.Close()
				return ErrOperationUncertain
			}
			if e = appendCmd.Close(); e != nil {
				c.Close()
				return ErrOperationUncertain
			}
			data, e := appendCmd.Wait()
			if e != nil {
				return ErrOperationUncertain
			}
			out.Stage = "append_accepted"
			if data.UID != 0 && data.UIDValidity != 0 {
				ref := model.Reference{AccountID: a.ID, Folder: p.Folder, UIDValidity: data.UIDValidity, UID: uint32(data.UID)}
				out.Candidates = []model.Reference{ref}
				if !checkpoint() {
					return journal.ErrStorage
				}
				if data.UIDValidity != p.UIDValidity {
					return ErrStaleReference
				}
				d, e := readDraft(ctx, c, ref)
				if e != nil {
					return e
				}
				out.Draft = &d
				if !verifiedDraft(p, d) {
					return ErrOperationUncertain
				}
				out.State = "succeeded"
				out.Stage = "verified"
				return nil
			}
			if !checkpoint() {
				return journal.ErrStorage
			}
			found, e := reconcileDraftSession(ctx, c, p)
			if e != nil {
				return e
			}
			out = found
			return nil
		})
		if e != nil {
			if out.State == "succeeded" {
				out.State = "uncertain"
			}
			out.Limitation = "verification_incomplete_reconcile"
		}
		if out.State == "succeeded" && p.Previous != nil {
			out.State = "uncertain"
			out.Stage = "revision_verified"
			if !checkpoint() {
				return finish()
			}
			current, err := s.GetDraft(ctx, a, *p.Previous)
			if err != nil {
				out.Limitation = "previous_changed_or_unavailable"
				return finish()
			}
			out.Current = &current
			if !current.IsDraft || current.Version != p.ExpectedVersion {
				out.Limitation = "draft_conflict_new_revision_retained"
				return finish()
			}
			out.State = "succeeded"
			out.Stage = "revision_verified_previous_retained"
			out.Limitation = "automatic_removal_unavailable_previous_retained"
		}
		return finish()
	})
	if e != nil {
		return model.DraftResult{}, e
	}
	var out model.DraftResult
	if len(r.Result) > 0 {
		if json.Unmarshal(r.Result, &out) != nil {
			return out, journal.ErrStorage
		}
	} else {
		out = model.DraftResult{PlanID: id, State: r.State, Stage: "recovered"}
	}
	// Journal recovery is authoritative even if checkpoint claimed a later stage.
	if r.State == "uncertain" || r.State == "running" {
		out.State = "uncertain"
	}
	return out, nil
}
func reconcileDraftSession(ctx context.Context, c *imapclient.Client, p model.DraftPlan) (model.DraftResult, error) {
	out := model.DraftResult{PlanID: p.PlanID, State: "uncertain", Stage: "reconciliation"}
	box, e := c.Select(p.Folder, &protocol.SelectOptions{ReadOnly: true}).Wait()
	if e != nil {
		return out, ErrRead
	}
	if box.UIDValidity != p.UIDValidity {
		return out, ErrStaleReference
	}
	search, e := c.UIDSearch(&protocol.SearchCriteria{Header: []protocol.SearchCriteriaHeaderField{{Key: "Message-ID", Value: "<" + p.MessageID + ">"}}}, nil).Wait()
	if e != nil {
		return out, ErrRead
	}
	// Bound expansion even for hostile compact UID ranges.
	set, ok := search.All.(protocol.UIDSet)
	if !ok {
		return out, ErrProtocol
	}
	count := uint64(0)
	for _, r := range set {
		if r.Start == 0 || r.Stop == 0 || r.Stop < r.Start {
			return out, ErrReadLimit
		}
		count += uint64(r.Stop) - uint64(r.Start) + 1
		if count > 20 {
			return out, ErrReadLimit
		}
	}
	for _, uid := range search.AllUIDs() {
		out.Candidates = append(out.Candidates, model.Reference{AccountID: p.AccountID, Folder: p.Folder, UIDValidity: p.UIDValidity, UID: uint32(uid)})
	}
	if len(out.Candidates) != 1 {
		out.Limitation = "no_unique_candidate_do_not_append_again"
		return out, nil
	}
	d, e := readDraft(ctx, c, out.Candidates[0])
	if e != nil {
		return out, e
	}
	out.Draft = &d
	if verifiedDraft(p, d) {
		out.State = "succeeded"
		out.Stage = "verified"
	} else {
		out.Limitation = "candidate_content_or_flags_differ"
	}
	return out, nil
}
func (s *Inspector) ReconcileDraft(ctx context.Context, a config.Account, id string) (model.DraftResult, error) {
	r, intent, e := s.loadDraft(a, id)
	if e != nil {
		return model.DraftResult{}, e
	}
	if r.State == "planned" {
		return model.DraftResult{PlanID: id, State: "planned", Stage: "not_applied"}, nil
	}
	var out model.DraftResult
	_, e = s.withSession(ctx, a, func(ctx context.Context, c *imapclient.Client) error {
		var e error
		out, e = reconcileDraftSession(ctx, c, intent.Plan)
		if e == nil && out.State == "succeeded" && intent.Plan.Previous != nil {
			current, err := readDraft(ctx, c, *intent.Plan.Previous)
			if err != nil {
				out.State = "uncertain"
				out.Limitation = "previous_changed_or_unavailable"
				return nil
			}
			out.Current = &current
			if !current.IsDraft || current.Version != intent.Plan.ExpectedVersion {
				out.State = "uncertain"
				out.Limitation = "draft_conflict_new_revision_retained"
			} else {
				out.Stage = "revision_verified_previous_retained"
				out.Limitation = "automatic_removal_unavailable_previous_retained"
			}
		}
		return e
	})
	if e != nil && !errors.Is(e, context.Canceled) {
		out.State = "uncertain"
		out.Limitation = "reconciliation_incomplete"
	}
	return out, e
}
