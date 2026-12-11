package localruntime

import (
	"context"
	"errors"
	"net/http"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/core"
	"github.com/birdordev/plumego/x/openapi"
)

const workspaceCopyRoute = workspaceRoot + "/copy"
const workspaceMoveRoute = workspaceRoot + "/move"

func registerWorkspaceCopy(app *core.App, store Store) error {
	return errors.Join(app.Post(workspaceCopyRoute, handler(store, app.Logger(), http.StatusCreated, submitWorkspaceCopy)),
		app.Post(workspaceMoveRoute, handler(store, app.Logger(), http.StatusCreated, submitWorkspaceMove)))
}

func submitWorkspaceMove(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input WorkspaceCopyBatch
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: 64 << 10}); err != nil {
		return nil, err
	}
	return store.submitWorkspaceTransfer(ctx, req.token, req.scope, req.id, input, true)
}

func submitWorkspaceCopy(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input WorkspaceCopyBatch
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: 64 << 10}); err != nil {
		return nil, err
	}
	return store.SubmitWorkspaceCopy(ctx, req.token, req.scope, req.id, input)
}

func workspaceCopyHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	submit := operation("submitLocalWorkspaceCopy", "201", "Atomically request one separately reviewed copy operation per selected file", true)
	item := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "source": openapi.String, "target": openapi.String, "sha256": openapi.String,
	}}
	submit.Body = &openapi.RequestBody{Required: true, Content: map[string]openapi.MediaType{
		"application/json": {Schema: openapi.Schema{Type: "object",
			Properties: map[string]openapi.Schema{"workspace": openapi.String, "generation": openapi.String, "items": {Type: "array", Items: &item}}}},
	}}
	hints["POST "+workspaceCopyRoute] = submit
	move := operation("submitLocalWorkspaceMove", "201", "Atomically request one separately reviewed move per selected file", true)
	move.Body = submit.Body
	hints["POST "+workspaceMoveRoute] = move
}
