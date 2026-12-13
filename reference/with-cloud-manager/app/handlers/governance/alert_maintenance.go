package governance

import (
	"context"
	"errors"
	"net/http"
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

const alertMaintenanceRoute = "/v1/tenants/:tenant/projects/:project/alert-maintenance-windows"

func RegisterAlertMaintenance(app *core.App, store alerts.Store) error {
	handler := alertMaintenanceHandler(store, app.Logger())
	return errors.Join(app.Get(alertMaintenanceRoute, handler), app.Post(alertMaintenanceRoute, handler),
		app.Post(alertMaintenanceRoute+"/:window/cancel", handler))
}

func alertMaintenanceHandler(store alerts.Store, logger plumelog.StructuredLogger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, ok := transport.RequestCredential(r)
		if !ok {
			writeAlertError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		scope := identity.Scope{Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project")}
		if !models.ValidRequestSegment(scope.Tenant) || !models.ValidRequestSegment(scope.Project) || r.URL.RawQuery != "" {
			writeAlertError(w, r, alerts.ErrInvalid, logger)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		created, item, err := dispatchAlertMaintenance(ctx, store, r, token, scope)
		if err != nil {
			writeAlertError(w, r, err, logger)
			return
		}
		if created {
			err = contract.WriteResponse(w, r, http.StatusCreated, item, nil)
		} else {
			err = contract.WriteResponse(w, r, http.StatusOK, item, nil)
		}
		if err != nil {
			logger.Warn("alert maintenance response write failed", plumelog.Fields{})
		}
	})
}

func dispatchAlertMaintenance(ctx context.Context, store alerts.Store, r *http.Request, token string, scope identity.Scope) (bool, any, error) {
	id := router.Param(r, "window")
	if r.Method == http.MethodPost && id == "" {
		var input alerts.ScheduleMaintenance
		if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: 4096}); err != nil {
			return false, nil, err
		}
		item, err := store.ScheduleMaintenance(ctx, token, scope, input)
		return true, item, err
	}
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		return false, nil, alerts.ErrInvalid
	}
	if id != "" {
		item, err := store.CancelMaintenance(ctx, token, scope, id)
		return false, item, err
	}
	list, err := store.MaintenanceWindows(ctx, token, scope)
	return false, list, err
}

func AlertMaintenanceHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	hints["GET "+alertMaintenanceRoute] = operation("listAlertMaintenanceWindows", "200", "List project alert maintenance windows as an administrator", false)
	create := operation("scheduleAlertMaintenanceWindow", "201", "Schedule a rule-scoped alert maintenance window in the project", true)
	create.Body = &openapi.RequestBody{Required: true, Description: "Provide a unique window ID, at least one rule, and both timestamps.", Content: map[string]openapi.MediaType{
		"application/json": {Schema: openapi.Schema{Type: "object",
			Properties: map[string]openapi.Schema{"id": openapi.String, "rules": {Type: "array", Items: &openapi.String},
				"starts_at": {Type: "string", Format: "date-time"}, "ends_at": {Type: "string", Format: "date-time"}}}},
	}}
	hints["POST "+alertMaintenanceRoute] = create
	hints["POST "+alertMaintenanceRoute+"/:window/cancel"] = operation("cancelAlertMaintenanceWindow", "200", "End a scheduled or active project alert maintenance window", true)
}
