package localruntime

import (
	"context"
	"errors"
	"net/http"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/core"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"
)

const workspaceEditsRoute = workspaceRoot + "/edits"
const workspaceArtifactRoute = operationItemRoute + "/workspace-payload"

func registerWorkspaceEdits(app *core.App, store Store) error {
	return errors.Join(
		app.Post(workspaceEditsRoute, handler(store, app.Logger(), http.StatusCreated, submitWorkspaceEdit)),
		app.Post(workspaceArtifactRoute, handler(store, app.Logger(), http.StatusOK, getWorkspaceEditArtifact)),
	)
}

func submitWorkspaceEdit(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input WorkspaceEditInput
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: workspaceReceiptLimit}); err != nil {
		return nil, err
	}
	return store.SubmitWorkspaceEdit(ctx, req.token, req.scope, req.id, input)
}

func getWorkspaceEditArtifact(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	op := router.Param(r, "operation")
	if r.URL.RawQuery != "" || !workspaceJobID.MatchString(op) {
		return nil, ErrInvalid
	}
	var input operationLeaseInput
	if err := decodeOperation(r, &input); err != nil {
		return nil, err
	}
	return store.workspaceEditArtifact(ctx, req.token, req.scope, req.id, op, input)
}

func workspaceEditHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	submit := operation("submitLocalWorkspaceEdit", "201", "Request approval of a revision-bound, encrypted UTF-8 file update", true)
	submit.Body = workspaceEditBody("id", "workspace", "generation", "path", "baseline_sha256", "replacement_sha256", "key_sha256", "sealed")
	hints["POST "+workspaceEditsRoute] = submit

	fetch := operation("fetchLocalWorkspaceArtifact", "200", "Read an encrypted edit artifact for its active, approved site lease", true)
	fetch.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
	fetch.Body = workspaceEditBody("sha256", "lease")
	hints["POST "+workspaceArtifactRoute] = fetch
}

func workspaceEditBody(fields ...string) *openapi.RequestBody {
	properties := make(map[string]openapi.Schema, len(fields))
	for _, field := range fields {
		properties[field] = openapi.String
	}
	if _, ok := properties["sealed"]; ok {
		properties["sealed"] = openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"public_key": openapi.String, "nonce": openapi.String, "data": openapi.String,
		}}
	}
	return &openapi.RequestBody{Required: true, Content: map[string]openapi.MediaType{
		"application/json": {Schema: openapi.Schema{Type: "object", Properties: properties}},
	}}
}
