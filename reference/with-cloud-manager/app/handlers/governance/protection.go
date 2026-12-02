package governance

import (
	"flag"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/internal/inventory"
)

const DatabaseProtectionRoute = transport.GovernanceRoute + "/database-protection"
const CacheProtectionRoute = transport.GovernanceRoute + "/cache-protection"

func protectionQuery(r *http.Request) (inventory.ProtectionQuery, error) {
	q := inventory.ProtectionQuery{
		Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project"),
		Window: inventory.DefaultProtectionWindow, MaxAge: inventory.DefaultProtectionWindow,
		Limit: inventory.DefaultProtectionLimit,
	}
	if len(r.URL.RawQuery) > 8192 {
		return q, inventory.ErrInvalidQuery
	}
	params, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return q, inventory.ErrInvalidQuery
	}
	for name, values := range params {
		if len(values) != 1 || values[0] == "" {
			return q, inventory.ErrInvalidQuery
		}
		switch value := values[0]; name {
		case "provider":
			q.Provider = value
		case "account":
			q.Account = value
		case "region":
			q.Region = value
		case "finding":
			q.Finding = value
		case "after":
			q.After = value
		case "window_seconds":
			q.Window, err = strconv.Atoi(value)
		case "max_age_seconds":
			q.MaxAge, err = strconv.Atoi(value)
		case "limit":
			q.Limit, err = strconv.Atoi(value)
		default:
			return q, inventory.ErrInvalidQuery
		}
		if err != nil {
			return q, inventory.ErrInvalidQuery
		}
	}
	return q, nil
}

func ProtectionOptions(command string, args []string) (url.Values, bool) {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	cloud := flags.String("provider", "", "")
	account := flags.String("account", "", "")
	region := flags.String("region", "", "")
	finding := flags.String("finding", "", "")
	after := flags.String("after", "", "")
	window := flags.Int("window-seconds", inventory.DefaultProtectionWindow, "")
	maxAge := flags.Int("max-age-seconds", inventory.DefaultProtectionWindow, "")
	limit := flags.Int("limit", inventory.DefaultProtectionLimit, "")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *limit < 1 || *limit > 100 ||
		*window < 60 || *window > 604800 || *maxAge < 60 || *maxAge > 2592000 {
		return nil, false
	}
	query := url.Values{"limit": {strconv.Itoa(*limit)}, "window_seconds": {strconv.Itoa(*window)}, "max_age_seconds": {strconv.Itoa(*maxAge)}}
	for key, value := range map[string]string{
		"provider": *cloud, "account": *account, "region": *region, "finding": *finding, "after": *after,
	} {
		if value != "" {
			query.Set(key, value)
		}
	}
	return query, true
}

func DatabaseProtectionOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	return protectionOpenAPI(readAuth, true)
}

func CacheProtectionOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	return protectionOpenAPI(readAuth, false)
}

func protectionOpenAPI(readAuth []openapi.SecurityRequirement, withRestoreWindows bool) openapi.Op {
	stamp := openapi.Schema{Type: "string", Format: "date-time"}
	evidence := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"status":      openapi.String,
		"observed_at": stamp, "latest_evidence_at": stamp, "scope": openapi.String,
		"schedule_enabled": openapi.Boolean, "last_refresh_outcome": openapi.String, "last_refresh_at": stamp,
	}}
	item := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "name": openapi.String, "account": openapi.String, "region": openapi.String,
		"provider": openapi.String, "product": openapi.String, "engine": openapi.String, "inventory_available": openapi.Boolean,
		"backups": evidence,
	}}
	counts := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"ready": openapi.Integer, "outdated": openapi.Integer, "missing": openapi.Integer,
		"stale": openapi.Integer, "unobserved": openapi.Integer, "unsupported": openapi.Integer,
	}}
	summary := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"total": openapi.Integer, "inventory_unavailable": openapi.Integer, "refresh_failed": openapi.Integer,
		"backups": counts,
	}}
	id, title := "listCacheProtection", "Report backup coverage of managed cache instances"
	findings, target := "inventory_unavailable, backup_attention, refresh_failed", "backup start time"
	if withRestoreWindows {
		item.Properties["restore_windows"] = evidence
		summary.Properties["restore_windows"] = counts
		id, title = "listDatabaseProtection", "Reconcile database backup and point-in-time recovery protections"
		findings, target = "inventory_unavailable, backup_attention, recovery_attention, refresh_failed", "backup start time or restore window end time"
	}
	report := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"as_of": stamp, "window_seconds": openapi.Integer, "max_age_seconds": openapi.Integer, "next": openapi.String,
		"items":   {Type: "array", Items: &item},
		"summary": summary,
	}}
	return openapi.Op{OperationID: id, Security: readAuth, Summary: title, Params: []openapi.Param{
		{Name: "provider", In: "query", Schema: openapi.String},
		{Name: "account", In: "query", Schema: openapi.String},
		{Name: "region", In: "query", Schema: openapi.String},
		{Name: "finding", In: "query", Schema: openapi.String, Description: "Filters details only. Supports " + findings + "."},
		{Name: "window_seconds", In: "query", Schema: openapi.Integer, Description: "Observation validity, 60 to 604800 seconds, default 86400 seconds."},
		{Name: "max_age_seconds", In: "query", Schema: openapi.Integer, Description: "Maximum age of the " + target + ", 60 to 2592000 seconds, default 86400 seconds."},
		{Name: "after", In: "query", Schema: openapi.String, Description: "Keep the filters and pass the next from the previous page."},
		{Name: "limit", In: "query", Schema: openapi.Integer, Description: "default 50, maximum 100."},
	}, Responses: map[string]openapi.Response{
		"200": {Description: "Project summary and instance details from the same database snapshot. The summary is independent of finding filters and cursors.",
			Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
				Type: "object", Properties: map[string]openapi.Schema{"data": report},
			}}}},
		"400": {Description: "invalid filters or cursor"}, "401": {Description: "credentials missing, expired, or invalid"},
		"403": {Description: "insufficient project permission"}, "503": {Description: "asset storage unavailable"},
	}}
}
