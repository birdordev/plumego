package governance

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/assets"
	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/internal/inventory"
)

const InventoryFreshnessRoute = transport.GovernanceRoute + "/inventory-freshness"
const BucketProtectionRoute = transport.GovernanceRoute + "/bucket-protection"

func ProtectionHandler[T any](read func(context.Context, string, inventory.ProtectionQuery) (T, error), logger plumelog.StructuredLogger) http.Handler {
	return assets.ServeInventory(protectionQuery, read,
		func(w http.ResponseWriter, r *http.Request, result T) error {
			return contract.WriteResponse(w, r, http.StatusOK, result, nil)
		}, logger)
}

func BucketProtectionHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
	return assets.ServeInventory(bucketProtectionQuery, store.BucketProtection,
		func(w http.ResponseWriter, r *http.Request, result inventory.BucketProtectionReport) error {
			return contract.WriteResponse(w, r, http.StatusOK, result, nil)
		}, logger)
}

func bucketProtectionQuery(r *http.Request) (inventory.BucketProtectionQuery, error) {
	q := inventory.BucketProtectionQuery{
		Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project"),
		Window: inventory.DefaultBucketProtectionWindow, Limit: inventory.DefaultBucketProtectionLimit,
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
		case "location":
			q.Location = value
		case "finding":
			q.Finding = value
		case "after":
			q.After = value
		case "window_seconds":
			q.Window, err = strconv.Atoi(value)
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

func BucketProtectionOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	dateTime := openapi.Schema{Type: "string", Format: "date-time"}
	observation := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"status": openapi.String, "state": openapi.String, "observed_at": dateTime,
	}}
	lifecycle := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"status": openapi.String, "state": openapi.String, "observed_at": dateTime, "expiration_configured": openapi.Boolean,
	}}
	item := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "name": openapi.String, "account": openapi.String,
		"provider": openapi.String, "location": openapi.String, "inventory_available": openapi.Boolean,
		"encryption": observation, "versioning": observation, "acl": observation, "public_access_block": observation,
		"replication": observation, "lifecycle": lifecycle, "retention": observation,
	}}
	counts := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"fresh": openapi.Integer, "stale": openapi.Integer, "unobserved": openapi.Integer, "flagged": openapi.Integer,
	}}
	blockCounts := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"fresh": openapi.Integer, "stale": openapi.Integer, "unobserved": openapi.Integer,
		"flagged": openapi.Integer, "not_applicable": openapi.Integer,
	}}
	report := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"as_of": dateTime, "window_seconds": openapi.Integer, "items": {Type: "array", Items: &item}, "next": openapi.String,
		"summary": {Type: "object", Properties: map[string]openapi.Schema{
			"total": openapi.Integer, "inventory_unavailable": openapi.Integer, "encryption": counts, "versioning": counts, "acl": counts,
			"public_access_block": blockCounts, "replication": counts, "lifecycle": counts, "retention": counts,
		}},
	}}
	return openapi.Op{OperationID: "listBucketProtection", Security: readAuth, Params: []openapi.Param{
		{Name: "provider", In: "query", Schema: openapi.String},
		{Name: "account", In: "query", Schema: openapi.String},
		{Name: "location", In: "query", Schema: openapi.String, Description: "The bucket's actual location."},
		{Name: "finding", In: "query", Schema: openapi.String,
			Description: "Filters details only. Supports inventory_unavailable, encryption_unconfigured, versioning_inactive, acl_public, " +
				"encryption_needs_observation, versioning_needs_observation, acl_needs_observation, public_access_block_incomplete, public_access_block_needs_observation, " +
				"replication_not_active, replication_needs_observation, lifecycle_expiration_configured, lifecycle_needs_observation, " +
				"retention_incomplete, retention_unconfigured, retention_pending_lock, and retention_needs_observation."},
		{Name: "window_seconds", In: "query", Schema: openapi.Integer, Description: "60 to 604800 seconds, default 86400 seconds."},
		{Name: "after", In: "query", Schema: openapi.String, Description: "Keep the filters and pass the next from the previous page."},
		{Name: "limit", In: "query", Schema: openapi.Integer, Description: "default 50, maximum 100."},
	}, Responses: map[string]openapi.Response{
		"200": {Description: "Bucket configuration summary and paginated details from the same database snapshot. The summary is independent of finding filters and cursors.",
			Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
				Type: "object", Properties: map[string]openapi.Schema{"data": report},
			}}}},
		"400": {Description: "invalid filters or cursor"}, "401": {Description: "credentials missing, expired, or invalid"},
		"403": {Description: "insufficient project permission"}, "503": {Description: "asset storage unavailable"},
	}}
}

func InventoryFreshnessHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
	return assets.ServeInventory(inventoryFreshnessQuery, store.Freshness,
		func(w http.ResponseWriter, r *http.Request, result inventory.FreshnessReport) error {
			return contract.WriteResponse(w, r, http.StatusOK, result, nil)
		}, logger)
}

func inventoryFreshnessQuery(r *http.Request) (inventory.FreshnessQuery, error) {
	q := inventory.FreshnessQuery{Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project"),
		Window: inventory.DefaultFreshnessWindow, Limit: inventory.DefaultFreshnessLimit}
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
		case "state":
			q.State = value
		case "dispatch_state":
			q.DispatchState = value
		case "scope":
			q.Scope = value
		case "order":
			q.Order = value
		case "after":
			q.After = value
		case "window_seconds":
			q.Window, err = strconv.Atoi(value)
		case "limit":
			q.Limit, err = strconv.Atoi(value)
		case "scope_fingerprint":
			if value != "true" && value != "false" {
				return q, inventory.ErrInvalidQuery
			}
			q.ScopeFingerprint = value == "true"
		case "repeat_since":
			q.RepeatSince, err = time.Parse(time.RFC3339Nano, value)
			if q.RepeatSince.IsZero() {
				return q, inventory.ErrInvalidQuery
			}
		default:
			return q, inventory.ErrInvalidQuery
		}
		if err != nil {
			return q, inventory.ErrInvalidQuery
		}
	}
	return q, nil
}

func InventoryFreshnessOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	dateTime := openapi.Schema{Type: "string", Format: "date-time"}
	item := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"account": openapi.String, "provider": openapi.String, "region": openapi.String, "kind": openapi.String, "target_id": openapi.String,
		"state": openapi.String, "running": {Type: "boolean"}, "completed_at": dateTime, "next_at": dateTime,
		"dispatch_state": openapi.String, "schedule_lease_until": dateTime,
		"account_lease_until": dateTime, "account_cooldown_until": dateTime,
	}}
	summary := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"total": openapi.Integer, "fresh": openapi.Integer, "stale": openapi.Integer, "pending": openapi.Integer,
	}}
	report := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"as_of": dateTime, "window_seconds": openapi.Integer, "summary": summary, "scope": openapi.String,
		"dispatch_summary": {Type: "object", Properties: map[string]openapi.Schema{
			"scheduled": openapi.Integer, "ready": openapi.Integer, "account_busy": openapi.Integer,
			"cooldown": openapi.Integer, "leased": openapi.Integer, "longest_ready_overdue_seconds": openapi.Integer,
		}},
		"scope_fingerprint": openapi.String, "scope_binding_fingerprint": openapi.String, "items": {Type: "array", Items: &item}, "next": openapi.String,
		"repeat_summary": {Type: "object", Properties: map[string]openapi.Schema{
			"since": dateTime, "window_basis": openapi.String,
			"completed_twice": openapi.Integer, "completed_once": openapi.Integer, "pending": openapi.Integer,
		}},
	}}
	return openapi.Op{OperationID: "listInventoryFreshness", Security: readAuth, Params: []openapi.Param{
		{Name: "provider", In: "query", Schema: openapi.String},
		{Name: "account", In: "query", Schema: openapi.String},
		{Name: "state", In: "query", Schema: openapi.String, Description: "Filters details only; supports fresh, stale, and pending."},
		{Name: "dispatch_state", In: "query", Schema: openapi.String, Description: "Filters details only; supports scheduled, ready, account_busy, cooldown, and leased."},
		{Name: "scope", In: "query", Schema: openapi.String,
			Description: "Use site to show Redfish and standalone Kubernetes schedules. Targeted plans are visible to their account's owning project. This scope omits full-inventory release fingerprints and repeat counts."},
		{Name: "order", In: "query", Schema: openapi.String, Description: "Sorts details by next_at in ascending scheduled time, with plan ID as the tiebreaker. Omit to sort by plan ID."},
		{Name: "window_seconds", In: "query", Schema: openapi.Integer, Description: "60 to 604800 seconds, default 900 seconds."},
		{Name: "after", In: "query", Schema: openapi.String, Description: "Keep the filters and pass the next from the previous page."},
		{Name: "limit", In: "query", Schema: openapi.Integer, Description: "default 50, maximum 100."},
		{Name: "scope_fingerprint", In: "query", Schema: openapi.Boolean, Description: "Returns fingerprints of the complete visible scope and its current credential revisions and schedule activations, independent of detail filters and pagination."},
		{Name: "repeat_since", In: "query", Schema: dateTime, Description: "Counts up to two full scans per visible scope that started on or after both this instant and the current schedule activation. Scans must complete by the snapshot under the current credential revision. Requires scope_fingerprint=true and microsecond precision."},
	}, Responses: map[string]openapi.Response{
		"200": {Description: "Enabled inventory schedules visible to the project, dispatch state, and complete scan freshness. The summary covers all schedules matching the account and provider filters.",
			Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
				Type: "object", Properties: map[string]openapi.Schema{"data": report},
			}}}},
		"400": {Description: "invalid filters or cursor"},
		"401": {Description: "credentials missing, expired, or invalid"},
		"403": {Description: "insufficient project permission"},
		"503": {Description: "inventory storage unavailable"},
	}}
}

const IdleInstancesRoute = transport.GovernanceRoute + "/idle-instances"

func IdleInstancesHandler(store inventory.Store, logger plumelog.StructuredLogger) http.Handler {
	return assets.ServeInventory(func(r *http.Request) (inventory.IdleQuery, error) {
		query, state, err := parseGovernanceReportQuery(r, false)
		return inventory.IdleQuery{Query: query, State: state}, err
	}, store.IdleInstances, func(w http.ResponseWriter, r *http.Request, page inventory.IdleInstances) error {
		return contract.WriteResponse(w, r, http.StatusOK, page, nil)
	}, logger)
}

func IdleReportOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	stamp := openapi.Schema{Type: "string", Format: "date-time"}
	number := openapi.Schema{Type: "number"}
	item := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"account": openapi.String, "region": openapi.String, "provider": openapi.String, "id": openapi.String,
		"name": openapi.String, "state": openapi.String, "reason": openapi.String,
		"evidence": {Type: "object", Properties: map[string]openapi.Schema{
			"from": stamp, "until": stamp, "period_seconds": openapi.Integer, "expected_samples": openapi.Integer,
			"cpu_samples": openapi.Integer, "network_samples": openapi.Integer, "cpu_peak_percent": number,
			"network_peak_bytes_per_second": number, "evidence_sha256": openapi.String,
		}},
		"collection": {Type: "object", Properties: map[string]openapi.Schema{"status": openapi.String, "next_at": stamp}},
	}}
	page := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"items": {Type: "array", Items: &item}, "next": openapi.String, "cpu_threshold_percent": openapi.Integer,
		"network_threshold_bytes_per_second": openapi.Integer,
	}}
	return openapi.Op{OperationID: "listIdleInstances", Security: readAuth,
		Params: []openapi.Param{
			{Name: "state", In: "query", Schema: openapi.String, Description: "candidate, active, insufficient, or not_running"},
			{Name: "account", In: "query", Schema: openapi.String},
			{Name: "region", In: "query", Schema: openapi.String},
			{Name: "cursor", In: "query", Schema: openapi.String},
			{Name: "limit", In: "query", Schema: openapi.Integer},
		}, Responses: map[string]openapi.Response{
			"200": {Description: "Seven-day instance utilization analysis and optional collection status for a project that owns both the account and the asset",
				Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"data": page}}}}},
			"400": {Description: "invalid filters or cursor"},
			"401": {Description: "credentials missing, expired, or invalid"},
			"403": {Description: "insufficient project permission"},
			"503": {Description: "inventory or analysis storage unavailable"},
		}}
}
