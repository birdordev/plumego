package localruntime

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/birdordev/plumego/x/openapi"
)

const recoveryLedgerRoute = "/v1/tenants/:tenant/projects/:project/recovery-operations"

func readRecoveryLedger(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if r.ContentLength != 0 || err != nil {
		return nil, ErrInvalid
	}
	var query recoveryLedgerQuery
	for name, items := range values {
		if len(items) != 1 || items[0] == "" {
			return nil, ErrInvalid
		}
		switch name {
		case "connector":
			query.Connector = items[0]
			if !validLabel.MatchString(query.Connector) {
				return nil, ErrInvalid
			}
		case "target":
			query.Target = items[0]
			if !validLabel.MatchString(query.Target) {
				return nil, ErrInvalid
			}
		case "kind":
			query.Kind = items[0]
			if !validRecoveryLedgerKind(query.Kind) {
				return nil, ErrInvalid
			}
		case "status":
			query.Status = items[0]
			if !validLocalOperationStatus(query.Status) {
				return nil, ErrInvalid
			}
		case "outcome":
			switch items[0] {
			case "met", "missed", "missed_rpo", "missed_rto", "missed_both", "pending", "overdue", "reconciliation", "unmeasured", "unbudgeted":
				query.Outcome = items[0]
			default:
				return nil, ErrInvalid
			}
		case "after":
			query.After = items[0]
		case "from", "through":
			day, err := time.Parse(time.DateOnly, items[0])
			if err != nil || day.Year() < 1 || day.Format(time.DateOnly) != items[0] {
				return nil, ErrInvalid
			}
			if name == "from" {
				query.From = &day
			} else {
				before := day.AddDate(0, 0, 1)
				query.Before = &before
			}
		default:
			return nil, ErrInvalid
		}
	}
	if query.From != nil && query.Before != nil && !query.From.Before(*query.Before) {
		return nil, ErrInvalid
	}
	return store.recoveryLedger(ctx, req.token, req.scope, query)
}

func recoveryLedgerHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	op := operation("listRecoveryOperations", "200", "List project-local recovery approvals and verified RPO/RTO measurements", false)
	op.Params = []openapi.Param{
		{Name: "connector", In: "query", Schema: openapi.String, Description: "Filter to one connector"},
		{Name: "target", In: "query", Schema: openapi.String, Description: "Exact recovery plan target name"},
		{Name: "kind", In: "query", Schema: openapi.String, Description: "Filter by recovery operation kind"},
		{Name: "status", In: "query", Schema: openapi.String, Description: "Filter by operation status"},
		{Name: "outcome", In: "query", Schema: openapi.String, Description: "Filter by recovery evidence: met, missed (any), missed_rpo (RPO only), missed_rto (RTO only), missed_both, pending, overdue (pending past RTO deadline), reconciliation (authorized writes awaiting verification), unmeasured, or unbudgeted"},
		{Name: "from", In: "query", Schema: openapi.Schema{Type: "string", Format: "date"}, Description: "First UTC creation date, inclusive"},
		{Name: "through", In: "query", Schema: openapi.Schema{Type: "string", Format: "date"}, Description: "Last UTC creation date, inclusive"},
		{Name: "after", In: "query", Schema: openapi.String, Description: "Opaque continuation for the same project and filters"},
	}
	op.Responses["400"] = openapi.Response{Description: "Invalid filter or continuation"}
	hints["GET "+recoveryLedgerRoute] = op
}
