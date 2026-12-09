package localruntime

import (
	"context"
	"errors"
	"net/http"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/core"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
)

const containerLogsRoute = containerItemRoute + "/logs"
const containerClaimRoute = containerEngineRoute + "/logs/claim"
const containerReceiptRoute = containerEngineRoute + "/logs/results/:log"

func registerContainerLogs(app *core.App, store Store) error {
	return errors.Join(
		app.Post(containerLogsRoute, handler(store, app.Logger(), http.StatusCreated, requestContainerLog)),
		app.Get(containerLogsRoute+"/:log", handler(store, app.Logger(), http.StatusOK, getContainerLog)),
		app.Post(containerClaimRoute, handler(store, app.Logger(), http.StatusOK, claimContainerLog)),
		app.Put(containerReceiptRoute, handler(store, app.Logger(), http.StatusOK, publishContainerLog)),
	)
}

func requestContainerLog(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key, err := containerRequest(r, req)
	uid := router.Param(r, "uid")
	if err != nil || !validSHA(uid) || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input struct {
		Lines int `json:"lines"`
	}
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: 1024}); err != nil {
		return nil, err
	}
	if input.Lines == 0 {
		input.Lines = 100
	}
	if input.Lines < 1 || input.Lines > 100 {
		return nil, ErrInvalid
	}
	return store.requestContainerLog(ctx, req.token, key, uid, input.Lines)
}

func getContainerLog(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key, err := containerRequest(r, req)
	uid, id := router.Param(r, "uid"), router.Param(r, "log")
	if err != nil || !validSHA(uid) || !validLabel.MatchString(id) || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	return store.getContainerLog(ctx, req.token, key, uid, id)
}

func claimContainerLog(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key, err := containerRequest(r, req)
	if err != nil || r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	return store.claimContainerLog(ctx, req.token, key)
}

func publishContainerLog(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key, err := containerRequest(r, req)
	id := router.Param(r, "log")
	if err != nil || !validLabel.MatchString(id) || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input ContainerLogReceipt
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: 32 << 10}); err != nil {
		return nil, err
	}
	if err := store.publishContainerLog(ctx, req.token, key, id, input); err != nil {
		return nil, err
	}
	return map[string]string{"id": id}, nil
}

func containerLogHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	for _, item := range []struct {
		method, path, id, status, description string
		agent                                 bool
		body                                  []string
	}{
		{"POST", containerLogsRoute, "requestContainerLog", "201", "Request normalized container diagnostics", false, nil},
		{"GET", containerLogsRoute + "/:log", "getContainerLog", "200", "Read the requester's container diagnostics", false, nil},
		{"POST", containerClaimRoute, "claimContainerLog", "200", "Claim one scoped container diagnostic request", true, nil},
		{"PUT", containerReceiptRoute, "publishContainerLog", "200", "Publish normalized and lease-bound container diagnostics", true, []string{"lease", "status"}},
	} {
		op := operation(item.id, item.status, item.description, item.method != "GET")
		if item.agent {
			op.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
		}
		if item.body != nil {
			op.Body = transport.ServiceCatalogBody(item.body, false)
		} else if item.path == containerLogsRoute {
			op.Body = &openapi.RequestBody{Required: true, Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"lines": openapi.Integer}}}}}
		}
		op.Responses["400"] = openapi.Response{Description: "Invalid diagnostic request"}
		op.Responses["404"] = openapi.Response{Description: "Diagnostic target not found in the approved scope"}
		op.Responses["409"] = openapi.Response{Description: "Diagnostic source, quota or lease is unavailable"}
		hints[item.method+" "+item.path] = op
	}
}
