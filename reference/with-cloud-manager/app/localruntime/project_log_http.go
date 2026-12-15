package localruntime

import (
	"context"
	"errors"
	"net/http"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/core"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/handlers/transport"
)

const nativeProjectLogsRoute = nativeProjectRoute + "/logs"
const nativeProjectLogClaimRoute = connectorRoute + "/native-project-log-claim"
const nativeProjectLogResultRoute = connectorRoute + "/native-project-log-results/:log"

func registerProjectLogs(app *core.App, store Store) error {
	return errors.Join(
		app.Post(nativeProjectLogsRoute, handler(store, app.Logger(), http.StatusCreated, requestProjectLog)),
		app.Get(nativeProjectLogsRoute+"/:log", handler(store, app.Logger(), http.StatusOK, getProjectLog)),
		app.Post(nativeProjectLogClaimRoute, handler(store, app.Logger(), http.StatusOK, claimProjectLog)),
		app.Put(nativeProjectLogResultRoute, handler(store, app.Logger(), http.StatusOK, publishProjectLog)),
	)
}

func requestProjectLog(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	name := router.Param(r, "application")
	if r.URL.RawQuery != "" || r.ContentLength != 0 || !delivery.ValidNativeProjectName(name) {
		return nil, ErrInvalid
	}
	return store.requestProjectLog(ctx, req.token, req.scope, req.id, name)
}

func getProjectLog(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	name, id := router.Param(r, "application"), router.Param(r, "log")
	if r.URL.RawQuery != "" || r.ContentLength != 0 || !validLabel.MatchString(id) || !delivery.ValidNativeProjectName(name) {
		return nil, ErrInvalid
	}
	return store.getProjectLog(ctx, req.token, req.scope, req.id, name, id)
}

func claimProjectLog(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	return store.claimProjectLog(ctx, req.token, req.scope, req.id)
}

func publishProjectLog(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	id := router.Param(r, "log")
	if !validLabel.MatchString(id) || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input projectLogReceipt
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: 32 << 10}); err != nil {
		return nil, err
	}
	if err := store.publishProjectLog(ctx, req.token, req.scope, req.id, id, input); err != nil {
		return nil, err
	}
	return map[string]string{"id": id}, nil
}

func projectLogHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	for _, item := range []struct{ method, path, id, status, description string }{
		{"POST", nativeProjectLogsRoute, "requestNativeProjectLog", "201", "Request projected journal entries for the current native project invocation"},
		{"GET", nativeProjectLogsRoute + "/:log", "getNativeProjectLog", "200", "Read the requester's native project diagnostics"},
		{"POST", nativeProjectLogClaimRoute, "claimNativeProjectLog", "200", "Claim one native project diagnostic request"},
		{"PUT", nativeProjectLogResultRoute, "publishNativeProjectLog", "200", "Publish a lease-bound diagnostic projection"},
	} {
		op := operation(item.id, item.status, item.description, item.method != "GET")
		if item.path == nativeProjectLogClaimRoute || item.path == nativeProjectLogResultRoute {
			op.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
		}
		if item.path == nativeProjectLogResultRoute {
			op.Body = transport.ServiceCatalogBody([]string{"lease", "status"}, false)
		}
		op.Responses["400"] = openapi.Response{Description: "Invalid diagnostic request"}
		op.Responses["409"] = openapi.Response{Description: "Diagnostic observation, quota or lease is unavailable"}
		hints[item.method+" "+item.path] = op
	}
}
