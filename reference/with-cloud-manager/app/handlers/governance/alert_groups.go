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

const alertGroupsRoute = "/v1/tenants/:tenant/projects/:project/alert-notification-groups"

func RegisterAlertGroups(app *core.App, store alerts.Store) error {
	handler := alertGroupHandler(store, app.Logger())
	return errors.Join(app.Get(alertGroupsRoute, handler), app.Put(alertGroupsRoute+"/:group", handler))
}

func alertGroupHandler(store alerts.Store, logger plumelog.StructuredLogger) http.Handler {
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
		value, err := dispatchAlertGroup(ctx, store, r, token, scope)
		if err != nil {
			writeAlertError(w, r, err, logger)
			return
		}
		if err := contract.WriteResponse(w, r, http.StatusOK, value, nil); err != nil {
			logger.Warn("alert group response write failed", plumelog.Fields{})
		}
	})
}

func dispatchAlertGroup(ctx context.Context, store alerts.Store, r *http.Request, token string, scope identity.Scope) (any, error) {
	if router.Param(r, "group") == "" {
		if r.ContentLength != 0 {
			return nil, alerts.ErrInvalid
		}
		return store.NotificationGroups(ctx, token, scope)
	}
	var change alerts.NotificationGroupChange
	if err := contract.DecodeUniqueJSONRequest(r, &change, contract.JSONRequestOptions{MaxBytes: 4096}); err != nil {
		return nil, err
	}
	return store.SaveNotificationGroup(ctx, token, scope, router.Param(r, "group"), change)
}

func AlertGroupHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	hints["GET "+alertGroupsRoute] = operation("listAlertNotificationGroups", "200", "List alert routing groups as a project administrator", false)
	update := operation("saveAlertNotificationGroup", "200", "Save a revision-checked project alert routing group", true)
	update.Body = &openapi.RequestBody{Required: true, Description: "Provide the revision (zero to create), enabled state, and rule names or a single wildcard.", Content: map[string]openapi.MediaType{
		"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"after": openapi.Integer, "enabled": {Type: "boolean"}, "rules": {Type: "array", Items: &openapi.String},
		}}},
	}}
	hints["PUT "+alertGroupsRoute+"/:group"] = update
}
