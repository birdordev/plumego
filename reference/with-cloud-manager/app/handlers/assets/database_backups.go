package assets

import (
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/internal/inventory"
)

func databaseBackupsQuery(r *http.Request) (inventory.DatabaseBackupQuery, error) {
	query := inventory.DatabaseBackupQuery{Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project"), ID: router.Param(r, "asset"), Limit: 50}
	if len(r.URL.RawQuery) > 2048 {
		return query, inventory.ErrInvalidQuery
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || values.Get("account") == "" || values.Get("region") == "" {
		return query, inventory.ErrInvalidQuery
	}
	for key, entries := range values {
		if len(entries) != 1 || entries[0] == "" {
			return query, inventory.ErrInvalidQuery
		}
		switch key {
		case "account":
			query.Account = entries[0]
		case "region":
			query.Region = entries[0]
		case "observed_at":
			query.ObservedAt, err = time.Parse(time.RFC3339Nano, entries[0])
		case "offset":
			query.Offset, err = strconv.Atoi(entries[0])
		case "limit":
			query.Limit, err = strconv.Atoi(entries[0])
		default:
			return query, inventory.ErrInvalidQuery
		}
		if err != nil {
			return query, inventory.ErrInvalidQuery
		}
	}
	return query, nil
}

func DatabaseBackupsOpenAPI(auth []openapi.SecurityRequirement) openapi.Op {
	return openapi.Op{OperationID: "getDatabaseBackups", Security: auth, Summary: "Read the backup metadata snapshot for inventoried managed databases",
		Params: []openapi.Param{
			{Name: "account", In: "query", Required: true, Schema: openapi.String},
			{Name: "region", In: "query", Required: true, Schema: openapi.String},
			{Name: "offset", In: "query", Schema: openapi.Integer, Description: "use the next_offset from the previous page"},
			{Name: "limit", In: "query", Schema: openapi.Integer, Description: "default 50, maximum 100"},
			{Name: "observed_at", In: "query", Schema: openapi.Schema{Type: "string", Format: "date-time"}, Description: "use the observed_at from the previous page to continue"},
		}, Responses: map[string]openapi.Response{
			"200": {Description: "Backup ID, type, mode, status, time, and optional byte size. Includes the snapshot collection and query windows."},
			"400": {Description: "invalid scope, pagination, or observation time"},
			"401": {Description: "invalid credentials"},
			"403": {Description: "invalid project authorization"},
			"404": {Description: "asset not visible or no snapshot for the current credentials"},
			"409": {Description: "observation snapshot changed; re-query from the first page"},
			"503": {Description: "inventory storage unavailable"},
		}}
}
