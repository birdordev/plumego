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

const workspaceRoot = connectorRoute + "/file-workspaces"
const workspaceRequests = workspaceRoot + "/requests"

func registerWorkspaceReads(app *core.App, store Store) error {
	return errors.Join(
		app.Get(workspaceRoot, handler(store, app.Logger(), http.StatusOK, workspaceCatalog)),
		app.Get(workspaceOperationHistoryRoute, handler(store, app.Logger(), http.StatusOK, readWorkspaceOperationHistory)),
		app.Post(workspaceRequests, handler(store, app.Logger(), http.StatusCreated, requestWorkspaceRead)),
		app.Get(workspaceRequests+"/:read", handler(store, app.Logger(), http.StatusOK, readWorkspaceState)),
		app.Delete(workspaceRequests+"/:read", handler(store, app.Logger(), http.StatusOK, releaseWorkspaceRead)),
		app.Post(workspaceRoot+"/claim", handler(store, app.Logger(), http.StatusOK, claimWorkspaceRead)),
		app.Put(workspaceRoot+"/receipts/:read", handler(store, app.Logger(), http.StatusOK, settleWorkspaceRead)),
	)
}

func workspaceCatalog(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	return store.WorkspaceCatalog(ctx, req.token, req.scope, req.id)
}

func requestWorkspaceRead(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input WorkspaceReadInput
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: 4096}); err != nil {
		return nil, err
	}
	return store.RequestWorkspaceRead(ctx, req.token, req.scope, req.id, input)
}

func readWorkspaceState(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	return store.WorkspaceRead(ctx, req.token, req.scope, req.id, router.Param(r, "read"))
}

func releaseWorkspaceRead(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	id := router.Param(r, "read")
	if err := store.releaseWorkspaceRead(ctx, req.token, req.scope, req.id, id); err != nil {
		return nil, err
	}
	return map[string]string{"id": id}, nil
}

func claimWorkspaceRead(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var sources workspaceSources
	if err := contract.DecodeUniqueJSONRequest(r, &sources, contract.JSONRequestOptions{MaxBytes: maxWorkspaceCatalogBytes}); err != nil {
		return nil, err
	}
	return store.claimWorkspaceRead(ctx, req.token, req.scope, req.id, sources)
}

func settleWorkspaceRead(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var receipt WorkspaceReadReceipt
	if err := contract.DecodeUniqueJSONRequest(r, &receipt, contract.JSONRequestOptions{MaxBytes: workspaceReceiptLimit}); err != nil {
		return nil, err
	}
	id := router.Param(r, "read")
	if err := store.settleWorkspaceRead(ctx, req.token, req.scope, req.id, id, receipt); err != nil {
		return nil, err
	}
	return map[string]string{"id": id}, nil
}

func workspaceReadHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	for _, next := range []struct {
		method, path, name, status, description string
		agent                                   bool
	}{
		{"GET", workspaceRoot, "listLocalWorkspaces", "200", "List recently advertised file workspaces readable by the project member", false},
		{"POST", workspaceRequests, "requestLocalWorkspaceRead", "201", "Admit a bounded workspace read with an ephemeral P-256 public key", false},
		{"GET", workspaceRequests + "/:read", "getLocalWorkspaceRead", "200", "Read the request owner's workspace task state and sealed result", false},
		{"DELETE", workspaceRequests + "/:read", "releaseLocalWorkspaceRange", "200", "Release an owned range or digest read and its temporary ciphertext", false},
		{"POST", workspaceRoot + "/claim", "claimLocalWorkspaceRead", "200", "Refresh connector workspaces and lease one eligible read", true},
		{"PUT", workspaceRoot + "/receipts/:read", "settleLocalWorkspaceRead", "200", "Apply a lease-bound encrypted read receipt", true},
	} {
		op := operation(next.name, next.status, next.description, next.method != "GET")
		if next.agent {
			op.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
		}
		if next.name == "requestLocalWorkspaceRead" {
			op.Body = &openapi.RequestBody{Required: true, Content: map[string]openapi.MediaType{
				"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
					"id": openapi.String, "workspace": openapi.String, "generation": openapi.String,
					"action": openapi.String, "path": openapi.String, "after": openapi.String,
					"filter": openapi.String, "descending": {Type: "boolean"}, "public_key": openapi.String,
					"offset": {Type: "integer"}, "revision": openapi.String,
				}}},
			}}
		}
		hints[next.method+" "+next.path] = op
	}
}
