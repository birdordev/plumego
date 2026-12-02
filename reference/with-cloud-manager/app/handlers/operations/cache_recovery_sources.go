package operationhttp

import (
	"net/http"
	"net/url"
	"strconv"

	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/internal/operations"
)

const CacheRecoverySourcesRoute = "/v1/tenants/:tenant/projects/:project/assets/caches/:asset/recovery-sources"

func CacheRecoverySourcesHandler(store operations.Store, logger plumelog.StructuredLogger) http.Handler {
	return serveOperationRequestQuery(cacheRecoverySourceQuery, store.ListCacheRecoverySources, logger)
}

func cacheRecoverySourceQuery(r *http.Request) (operations.CacheRecoverySourceQuery, error) {
	q := operations.CacheRecoverySourceQuery{SourceID: router.Param(r, "asset"), Limit: operations.DefaultOperationPageSize}
	if len(r.URL.RawQuery) > 2048 {
		return q, operations.ErrInvalidQuery
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || values.Get("account") == "" || values.Get("region") == "" {
		return q, operations.ErrInvalidQuery
	}
	for key, entries := range values {
		if len(entries) != 1 || entries[0] == "" {
			return q, operations.ErrInvalidQuery
		}
		switch key {
		case "account":
			q.Account = entries[0]
		case "region":
			q.Region = entries[0]
		case "cursor":
			q.Cursor = entries[0]
		case "limit":
			q.Limit, err = strconv.Atoi(entries[0])
			if err != nil {
				return q, operations.ErrInvalidQuery
			}
		default:
			return q, operations.ErrInvalidQuery
		}
	}
	return q, nil
}

func CacheRecoverySourcesOpenAPI(auth []openapi.SecurityRequirement) openapi.Op {
	timeSchema := openapi.Schema{Type: "string", Format: "date-time"}
	source := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"backup_operation_id": openapi.String, "completed_at": timeSchema, "not_after": timeSchema, "file_count": openapi.Integer,
	}}
	page := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"items": {Type: "array", Items: &source}, "next": openapi.String,
	}}
	return openapi.Op{OperationID: "listCacheRecoverySources", Security: auth, Summary: "List completed Alibaba classic Redis backup operations for a recovery request",
		Params: []openapi.Param{
			{Name: "account", In: "query", Required: true, Schema: openapi.String},
			{Name: "region", In: "query", Required: true, Schema: openapi.String},
			{Name: "cursor", In: "query", Schema: openapi.String, Description: "Use next from the last page for the same source and revisions"},
			{Name: "limit", In: "query", Schema: openapi.Integer, Description: "Default 50, maximum 100"},
		}, Responses: map[string]openapi.Response{
			"200": {Description: "Local backup candidates ordered by completion time. not_after is the upper bound from the backup ledger. Live shard and file checks still apply before dispatch.",
				Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"data": page}}}}},
			"400": {Description: "Invalid filters or cursor"},
			"401": {Description: "Invalid credentials"},
			"403": {Description: "The caller cannot request recovery for the current source and account"},
			"503": {Description: "Operation history is unavailable"},
		}}
}
