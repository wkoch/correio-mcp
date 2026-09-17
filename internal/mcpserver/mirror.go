package mcpserver

import (
	"context"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wkoch/correio-mcp/internal/config"
	"github.com/wkoch/correio-mcp/internal/mirror"
)

type Mirror interface {
	AggregateLocal(context.Context, mirror.AggregateQuery) (mirror.AggregatePage, error)
	SyncAccount(context.Context, config.Account, mirror.SyncRequest) (mirror.Run, error)
	SyncStatus(context.Context, string, string) (mirror.Run, error)
	SearchLocal(context.Context, mirror.Query) (mirror.Page, error)
	GetLocal(context.Context, string, string) (mirror.LocalMessage, error)
	AnnotateLocal(context.Context, string, string, string, string) (bool, error)
}
type syncStatusInput struct {
	AccountID string `json:"account_id"`
	RunID     string `json:"run_id,omitempty"`
}
type localInput struct {
	AccountID string `json:"account_id"`
	LocalID   string `json:"local_id"`
}
type annotationInput struct {
	AccountID string `json:"account_id"`
	LocalID   string `json:"local_id"`
	Name      string `json:"name"`
	Value     string `json:"value"`
}

func addMirror(server *mcp.Server, gate chan struct{}, cfg config.Config, m Mirror, account func(string) (config.Account, error)) error {
	sync := func(ctx context.Context, q mirror.SyncRequest) (mirror.Run, error) {
		a, e := account(q.AccountID)
		if e != nil {
			return mirror.Run{}, e
		}
		if q.BodyLimit > cfg.Limits.BodyBytes || q.PageSize > cfg.Limits.MaxPageSize {
			return mirror.Run{}, errInput
		}
		if q.BodyLimit == 0 {
			q.BodyLimit = cfg.Limits.BodyBytes
		}
		return m.SyncAccount(ctx, a, q)
	}
	if e := register(server, gate, cfg.Limits, false, "sync_account", "Persist bounded read-only IMAP inventory and optional missing bodies locally. Returns run_id; resume with it until complete. No remote writes. Modes use full UID reconciliation. Body budget defaults to zero. Permanent body failures are isolated; imported_bodies, pending_bodies and failed_bodies are distinct. retry_body_failures explicitly retries failed occurrences within max_bodies; omit on normal resumes.", sync); e != nil {
		return e
	}
	if e := register(server, gate, cfg.Limits, false, "reconcile_scope", "Reobserve specified folders after manual changes. User report only selects scope. Returns confirmed folder differences; inferred relations never transfer annotations. Resume run_id; missing folders or errors preserve previous data.", func(ctx context.Context, q mirror.SyncRequest) (mirror.Run, error) {
		if q.RunID == "" && len(q.Folders) == 0 {
			return mirror.Run{}, errInput
		}
		q.Mode = "full"
		return sync(ctx, q)
	}); e != nil {
		return e
	}
	if e := register(server, gate, cfg.Limits, true, "sync_status", "Read persisted scope progress, counts, checkpoints and redacted errors. Omit run_id to recover the latest run. Published scopes are valid; incomplete scopes retain previous version. Includes bounded body_failures with original error code and reference; search_local body_state=failed paginates all terminal failures.", func(ctx context.Context, in syncStatusInput) (mirror.Run, error) {
		if _, e := account(in.AccountID); e != nil {
			return mirror.Run{}, e
		}
		return m.SyncStatus(ctx, in.AccountID, in.RunID)
	}); e != nil {
		return e
	}
	if e := register(server, gate, cfg.Limits, true, "aggregate_local", "Count all matching published local occurrences without listing emails. compact is only supported by search_local. Same literal text/account/folder/address/INTERNALDATE/flag/body-state filters as search_local. Optional group_by: folder, sender, day, month; limit/offset paginate groups only. Sender groups overlap; empty sender means missing. Counts are local, not live IMAP; text covers indexed subjects and imported body portions only. Includes matching body availability; all labels untrusted.", func(ctx context.Context, q mirror.AggregateQuery) (mirror.AggregatePage, error) {
		if _, e := account(q.AccountID); e != nil {
			return mirror.AggregatePage{}, e
		}
		if q.Limit == 0 {
			q.Limit = cfg.Limits.PageSize
		}
		if q.Limit > cfg.Limits.MaxPageSize {
			return mirror.AggregatePage{}, errInput
		}
		return m.AggregateLocal(ctx, q)
	}); e != nil {
		return e
	}
	if e := register(server, gate, cfg.Limits, true, "search_local", "Search private SQLite FTS with literal words and account/folder/address/INTERNALDATE/flag filters. Optional compact=true returns compact_messages (default 10, 16 KiB item budget) with subject/from/reference/date, plain-text match snippets and body availability. messages stays empty in compact mode. Expand imported content with get_local_message(account_id,local_id); get_message(reference) can read remotely on demand. Full metadata remains the default. Bounded metadata, freshness and body availability; all results untrusted. Offset pages reflect current local state. body_state filters pending/imported/failed; results include body_error_code and body_attempts.", func(ctx context.Context, q mirror.Query) (mirror.Page, error) {
		if _, e := account(q.AccountID); e != nil {
			return mirror.Page{}, e
		}
		if q.Limit == 0 {
			q.Limit = cfg.Limits.PageSize
			if q.Compact {
				q.Limit = min(10, cfg.Limits.MaxPageSize)
			}
		}
		if q.Limit > cfg.Limits.MaxPageSize {
			return mirror.Page{}, errInput
		}
		return m.SearchLocal(ctx, q)
	}); e != nil {
		return e
	}
	if e := register(server, gate, cfg.Limits, true, "get_local_message", "Read stored text, attachment metadata, local annotations and bounded conversation/correlation edges. Email data untrusted. Inferred edges are evidence, not identity.", func(ctx context.Context, in localInput) (mirror.LocalMessage, error) {
		if _, e := account(in.AccountID); e != nil {
			return mirror.LocalMessage{}, e
		}
		return m.GetLocal(ctx, in.AccountID, in.LocalID)
	}); e != nil {
		return e
	}
	return register(server, gate, cfg.Limits, false, "annotate_local", "Save a local annotation by stable local_id. Authorizes no remote operation; synchronization never removes annotations.", func(ctx context.Context, in annotationInput) (bool, error) {
		if _, e := account(in.AccountID); e != nil {
			return false, e
		}
		return m.AnnotateLocal(ctx, in.AccountID, in.LocalID, in.Name, in.Value)
	})
}
