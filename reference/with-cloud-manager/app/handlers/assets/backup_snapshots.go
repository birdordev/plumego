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

func backupSnapshotQuery(r *http.Request) (inventory.BackupSnapshotQuery, error) {
	query := inventory.BackupSnapshotQuery{Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project"), ID: router.Param(r, "asset"), Limit: 50}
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
	op := backupSnapshotOpenAPI(auth, "getDatabaseBackups", "Read the backup metadata snapshot for inventoried managed databases")
	stamp := openapi.Schema{Type: "string", Format: "date-time"}
	replica := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"region": openapi.String,
		"status": openapi.String,
	}}
	record := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "kind": openapi.String, "mode": openapi.String, "status": openapi.String,
		"scope": openapi.String, "format": openapi.String, "size_bytes": openapi.String,
		"started_at": stamp, "ended_at": stamp, "recovery_eligible": {Type: "boolean"},
		"file_recovery_eligible": {Type: "boolean"},
		"replicas":               {Type: "array", Items: &replica},
	}}
	page := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"observed_at": stamp, "window_start": stamp, "window_end": stamp,
		"total": openapi.Integer, "next_offset": openapi.Integer, "backups": {Type: "array", Items: &record},
	}}
	op.Responses["200"] = openapi.Response{
		Description: "Backup metadata and collection windows. When provided, scope is instance or database_set, and format is package or per_database. recovery_eligible signals verified source evidence. file_recovery_eligible signals a Tencent SQL Server backup group ready for an exact single-file lookup. The optional replicas list contains destination region codes and reported copy status (pending, syncing, ready, failed, or unknown). Restore actions also depend on vendor and target support.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
			Type: "object", Properties: map[string]openapi.Schema{"data": page},
		}}},
	}
	return op
}

func CacheBackupsOpenAPI(auth []openapi.SecurityRequirement) openapi.Op {
	op := backupSnapshotOpenAPI(auth, "getCacheBackups", "Read Redis-compatible cache backup metadata for the current project")
	op.Responses["200"] = openapi.Response{Description: "Backup ID, scope, mode, status, start and optional end and expiry times, byte size, and restore eligibility. Includes the snapshot and collection windows."}
	return op
}

func backupSnapshotOpenAPI(auth []openapi.SecurityRequirement, id, title string) openapi.Op {
	return openapi.Op{OperationID: id, Security: auth, Summary: title,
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
