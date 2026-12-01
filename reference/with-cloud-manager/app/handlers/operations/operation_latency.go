package operationhttp

import (
	"flag"
	"io"
	"net/url"
	"time"

	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/internal/operations"
)

const OperationLatencyRoute = "/v1/tenants/:tenant/projects/:project/operation-latency"

func parseLatencyQuery(raw string) (operations.LatencyFilter, error) {
	var filter operations.LatencyFilter
	if len(raw) > 4096 {
		return filter, operations.ErrInvalidQuery
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return filter, operations.ErrInvalidQuery
	}
	for name, list := range values {
		if len(list) != 1 || list[0] == "" {
			return filter, operations.ErrInvalidQuery
		}
		switch name {
		case "from":
			filter.From, err = time.Parse(time.RFC3339Nano, list[0])
		case "until":
			filter.Until, err = time.Parse(time.RFC3339Nano, list[0])
		case "account":
			filter.Account = list[0]
		case "region":
			filter.Region = list[0]
		case "action":
			filter.Action = list[0]
		case "worker_revision":
			filter.WorkerRevision = list[0]
		case "operation_ids_sha256", "operation_targets_sha256", "operation_resources_sha256":
			if list[0] != "true" && list[0] != "false" {
				return filter, operations.ErrInvalidQuery
			}
			enabled := list[0] == "true"
			switch name {
			case "operation_ids_sha256":
				filter.OperationIDsHash = enabled
			case "operation_targets_sha256":
				filter.OperationTargetsHash = enabled
			case "operation_resources_sha256":
				filter.OperationResourcesHash = enabled
			}
		default:
			return filter, operations.ErrInvalidQuery
		}
		if err != nil {
			return filter, operations.ErrInvalidQuery
		}
	}
	if !filter.Valid() {
		return filter, operations.ErrInvalidQuery
	}
	return filter, nil
}

func LatencyClientQuery(args []string) (url.Values, bool) {
	flags := flag.NewFlagSet("latency", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	for _, name := range []string{"from", "until", "account", "region", "action", "worker-revision"} {
		flags.String(name, "", "")
	}
	flags.Bool("operation-ids-sha256", false, "")
	flags.Bool("operation-targets-sha256", false, "")
	if flags.Parse(args) != nil || flags.NArg() != 0 {
		return nil, false
	}
	query := make(url.Values, 5)
	flags.Visit(func(option *flag.Flag) {
		name := option.Name
		switch name {
		case "operation-ids-sha256":
			name = "operation_ids_sha256"
		case "operation-targets-sha256":
			name = "operation_targets_sha256"
		case "worker-revision":
			name = "worker_revision"
		}
		query.Set(name, option.Value.String())
	})
	_, err := parseLatencyQuery(query.Encode())
	return query, err == nil
}

func OperationLatencyOpenAPI(auth []openapi.SecurityRequirement) openapi.Op {
	date := openapi.Schema{Type: "string", Format: "date-time"}
	stats := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"samples": openapi.Integer, "p50_ms": openapi.Integer, "p95_ms": openapi.Integer, "max_ms": openapi.Integer,
	}}
	properties := func() map[string]openapi.Schema {
		return map[string]openapi.Schema{
			"accepted": openapi.Integer, "enqueued": openapi.Integer, "succeeded": openapi.Integer,
			"failed": openapi.Integer, "needs_review": openapi.Integer, "pending": openapi.Integer,
			"enqueue_to_first_lease": stats, "dispatch_to_observed_success": stats,
		}
	}
	provider := openapi.Schema{Type: "object", Properties: properties()}
	provider.Properties["provider"] = openapi.String
	report := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"as_of": date, "from": date, "until": date, "summary": {Type: "object", Properties: properties()},
		"providers": {Type: "array", Items: &provider}, "operation_ids_sha256": openapi.String, "operation_targets_sha256": openapi.String,
		"operation_resources_sha256": openapi.String,
		"worker_revision_evidence": {Type: "object", Properties: map[string]openapi.Schema{
			"revision": openapi.String, "matched": openapi.Integer, "not_dispatched": openapi.Integer, "unverified": openapi.Integer,
		}},
		"scope": {Type: "object", Properties: map[string]openapi.Schema{
			"tenant": openapi.String, "project": openapi.String, "account": openapi.String, "region": openapi.String, "action": openapi.String,
		}},
	}}
	return openapi.Op{OperationID: "getProjectOperationLatency", Security: auth, Params: []openapi.Param{
		{Name: "from", In: "query", Schema: date, Required: true}, {Name: "until", In: "query", Schema: date, Required: true},
		{Name: "account", In: "query", Schema: openapi.String}, {Name: "region", In: "query", Schema: openapi.String},
		{Name: "action", In: "query", Schema: openapi.String},
		{Name: "operation_ids_sha256", In: "query", Schema: openapi.Boolean, Description: "SHA-256 of the operation IDs selected by acceptance time, sorted by byte order and newline-separated"},
		{Name: "operation_targets_sha256", In: "query", Schema: openapi.Boolean, Description: "SHA-256 of operation ID and asset ID bindings from the same cohort snapshot. Requires account, region, action and operation_ids_sha256=true."},
		{Name: "operation_resources_sha256", In: "query", Schema: openapi.Boolean, Description: "SHA-256 of operation ID, resource kind, asset ID and volume ID from the same cohort snapshot. Requires account, region, action and operation_ids_sha256=true."},
		{Name: "worker_revision", In: "query", Schema: openapi.String, Description: "Expected lowercase Git commit for the entire cohort. Requires account, region, action and operation_ids_sha256=true."},
	}, Responses: map[string]openapi.Response{
		"200": {Description: "Selects operations by acceptance time and summarizes first claim plus automatic success convergence latency; millisecond percentiles cover only samples with evidence.",
			Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
				Type: "object", Properties: map[string]openapi.Schema{"data": report},
			}}}},
		"400": {Description: "Invalid filter or a time window longer than 31 days"}, "401": {Description: "Missing, expired or invalid credential"},
		"403": {Description: "Insufficient project permission"}, "422": {Description: "Window contains more than 10000 operations"},
		"503": {Description: "Operation ledger unavailable or connected to a PostgreSQL standby"},
	}}
}
