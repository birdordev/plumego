package localruntime

import (
	"context"
	"net/http"
	"net/url"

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
		case "kind":
			query.Kind = items[0]
			if !validRecoveryLedgerKind(query.Kind) {
				return nil, ErrInvalid
			}
		case "status":
			query.Status = items[0]
			if !validRecoveryLedgerStatus(query.Status) {
				return nil, ErrInvalid
			}
		case "after":
			query.After = items[0]
		default:
			return nil, ErrInvalid
		}
	}
	return store.recoveryLedger(ctx, req.token, req.scope, query)
}

func validRecoveryLedgerStatus(status string) bool {
	switch status {
	case operationRequested, operationApproved, operationClaimed, operationSucceeded, operationRejected, operationUncertain, operationCancelled:
		return true
	default:
		return false
	}
}

func recoveryLedgerHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	op := operation("listRecoveryOperations", "200", "List project-local recovery approvals and verified RPO/RTO measurements", false)
	op.Params = []openapi.Param{
		{Name: "connector", In: "query", Schema: openapi.String, Description: "Filter to one connector"},
		{Name: "kind", In: "query", Schema: openapi.String, Description: "Filter by recovery operation kind"},
		{Name: "status", In: "query", Schema: openapi.String, Description: "Filter by operation status"},
		{Name: "after", In: "query", Schema: openapi.String, Description: "Opaque continuation for the same project and filters"},
	}
	op.Responses["400"] = openapi.Response{Description: "Invalid filter or continuation"}
	hints["GET "+recoveryLedgerRoute] = op
}
