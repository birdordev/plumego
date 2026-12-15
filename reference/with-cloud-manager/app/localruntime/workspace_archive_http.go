package localruntime

import (
	"context"
	"net/http"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/core"
	"github.com/birdordev/plumego/x/openapi"
)

const workspaceArchiveRoute = workspaceRoot + "/archive"

func registerWorkspaceArchive(app *core.App, store Store) error {
	return app.Post(workspaceArchiveRoute, handler(store, app.Logger(), http.StatusCreated, submitWorkspaceArchive))
}

func submitWorkspaceArchive(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input workspaceArchiveInput
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: 64 << 10}); err != nil {
		return nil, err
	}
	return store.submitWorkspaceArchive(ctx, req.token, req.scope, req.id, input)
}

func workspaceArchiveHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	submit := operation("submitLocalWorkspaceArchive", "201", "Request approval to create or extract a ZIP or TAR.GZ archive", true)
	file := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"path": openapi.String, "sha256": openapi.String,
	}}
	submit.Body = &openapi.RequestBody{Required: true, Content: map[string]openapi.MediaType{
		"application/json": {Schema: openapi.Schema{Type: "object",
			Properties: map[string]openapi.Schema{"id": openapi.String, "workspace": openapi.String, "generation": openapi.String,
				"action": openapi.String, "target": openapi.String, "files": {Type: "array", Items: &file}}}},
	}}
	hints["POST "+workspaceArchiveRoute] = submit
}
