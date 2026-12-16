package governance

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/core"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/identity"
)

const alertDeliveryRoute = "/v1/tenants/:tenant/projects/:project/alert-delivery-failures"
const alertDeliveryRetryRoute = alertDeliveryRoute + "/:sink/:event/retry"

func RegisterAlertDelivery(app *core.App, store alerts.Store) error {
	handler := alertDeliveryHandler(store, app.Logger())
	return errors.Join(app.Get(alertDeliveryRoute, handler), app.Post(alertDeliveryRetryRoute, handler))
}

func alertDeliveryHandler(store alerts.Store, logger plumelog.StructuredLogger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, ok := transport.RequestCredential(r)
		if !ok {
			writeAlertError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		scope := identity.Scope{Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project")}
		if !models.ValidRequestSegment(scope.Tenant) || !models.ValidRequestSegment(scope.Project) {
			writeAlertError(w, r, alerts.ErrInvalid, logger)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		item, err := dispatchAlertDelivery(ctx, store, r, token, scope)
		if err != nil {
			writeAlertError(w, r, err, logger)
			return
		}
		if err := contract.WriteResponse(w, r, http.StatusOK, item, nil); err != nil {
			logger.Warn("alert delivery response write failed", plumelog.Fields{})
		}
	})
}

func dispatchAlertDelivery(ctx context.Context, store alerts.Store, r *http.Request, token string, scope identity.Scope) (any, error) {
	if r.Method == http.MethodPost {
		if r.URL.RawQuery != "" {
			return nil, alerts.ErrInvalid
		}
		var change struct {
			FailedAt time.Time `json:"failed_at"`
		}
		if err := contract.DecodeUniqueJSONRequest(r, &change, contract.JSONRequestOptions{MaxBytes: 1024}); err != nil {
			return nil, err
		}
		return store.RetryAlertDelivery(ctx, token, scope, router.Param(r, "sink"), router.Param(r, "event"), change.FailedAt)
	}
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		return nil, alerts.ErrInvalid
	}
	query, err := alertDeliveryQuery(r.URL.RawQuery)
	if err != nil {
		return nil, err
	}
	return store.AlertDeliveryFailures(ctx, token, scope, query)
}

func alertDeliveryQuery(raw string) (alerts.AlertDeliveryQuery, error) {
	query := alerts.AlertDeliveryQuery{Limit: alerts.DefaultLimit}
	if len(raw) > 1024 {
		return query, alerts.ErrInvalid
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return query, alerts.ErrInvalid
	}
	for key, entries := range values {
		if len(entries) != 1 || entries[0] == "" {
			return query, alerts.ErrInvalid
		}
		switch key {
		case "view":
			query.History = entries[0] == "history"
			if !query.History && entries[0] != "failed" {
				return query, alerts.ErrInvalid
			}
		case "cursor":
			query.Cursor = entries[0]
		case "ref":
			query.Reference = entries[0]
		case "sink":
			query.Sink = entries[0]
		case "limit":
			query.Limit, err = strconv.Atoi(entries[0])
			if err != nil || query.Limit < 1 || query.Limit > 100 {
				return query, alerts.ErrInvalid
			}
		default:
			return query, alerts.ErrInvalid
		}
	}
	return query, nil
}

func AlertDeliveryHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	list := operation("listAlertDeliveryFailures", "200", "List terminal alert failures or operator requeue history within this project as an administrator", false)
	list.Params = []openapi.Param{
		{Name: "view", In: "query", Schema: openapi.String, Description: "failed (default) or history"},
		{Name: "cursor", In: "query", Schema: openapi.String},
		{Name: "limit", In: "query", Schema: openapi.Integer},
		{Name: "ref", In: "query", Schema: openapi.String, Description: "Six lowercase hexadecimal characters from the end of the alert ID"},
		{Name: "sink", In: "query", Schema: openapi.String, Description: "Exact registered destination identifier"},
	}
	hints["GET "+alertDeliveryRoute] = list
	retry := operation("retryAlertDelivery", "200", "Requeue the failed alert for the registered destination, or return the existing receipt for the same failure", true)
	retry.Body = &openapi.RequestBody{Required: true, Description: "Provide the exact failed_at from the listed failure.", Content: map[string]openapi.MediaType{
		"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"failed_at": {Type: "string", Format: "date-time"}}}},
	}}
	hints["POST "+alertDeliveryRetryRoute] = retry
}
