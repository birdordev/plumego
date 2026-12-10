package localruntime

import (
	"context"
	"net/http"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/core"
	"github.com/birdordev/plumego/x/openapi"
)

const workspaceRecycleRoute = workspaceRoot + "/recycle"

func registerWorkspaceRecycle(app *core.App, store Store) error {
	return app.Post(workspaceRecycleRoute, handler(store, app.Logger(), http.StatusCreated, submitWorkspaceRecycle))
}

func submitWorkspaceRecycle(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input WorkspaceRecycleBatch
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: 24 << 10}); err != nil {
		return nil, err
	}
	return store.SubmitWorkspaceRecycle(ctx, req.token, req.scope, req.id, input)
}

func workspaceRecycleHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	submit := operation("submitLocalWorkspaceRecycle", "201", "Atomically request one separately reviewed recycle or restore operation per selected file", true)
	item := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "path": openapi.String, "sha256": openapi.String, "origin": openapi.String,
	}}
	submit.Body = &openapi.RequestBody{Required: true, Content: map[string]openapi.MediaType{
		"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"workspace": openapi.String, "generation": openapi.String, "action": openapi.String,
			"items": {Type: "array", Items: &item},
		}}},
	}}
	hints["POST "+workspaceRecycleRoute] = submit
}
