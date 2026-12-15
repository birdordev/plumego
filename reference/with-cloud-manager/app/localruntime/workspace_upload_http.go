package localruntime

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/core"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"
)

const workspaceUploadsRoute = workspaceRoot + "/uploads"
const workspaceUploadItemRoute = workspaceUploadsRoute + "/:upload"
const workspaceUploadFetchRoute = operationItemRoute + "/workspace-upload"

func registerWorkspaceUploads(app *core.App, store Store) error {
	return errors.Join(
		app.Post(workspaceUploadsRoute, handler(store, app.Logger(), http.StatusCreated, startWorkspaceUpload)),
		app.Get(workspaceUploadItemRoute, handler(store, app.Logger(), http.StatusOK, getWorkspaceUpload)),
		app.Put(workspaceUploadItemRoute, handler(store, app.Logger(), http.StatusOK, putWorkspaceUpload)),
		app.Delete(workspaceUploadItemRoute, handler(store, app.Logger(), http.StatusOK, discardWorkspaceUpload)),
		app.Post(workspaceUploadItemRoute+"/submit", handler(store, app.Logger(), http.StatusCreated, submitWorkspaceUpload)),
		app.Post(workspaceUploadFetchRoute, handler(store, app.Logger(), http.StatusOK, fetchWorkspaceUpload)),
	)
}

func startWorkspaceUpload(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var manifest WorkspaceUploadManifest
	if err := contract.DecodeUniqueJSONRequest(r, &manifest, contract.JSONRequestOptions{MaxBytes: 4096}); err != nil {
		return nil, err
	}
	return store.StartWorkspaceUpload(ctx, req.token, req.scope, req.id, manifest)
}

func getWorkspaceUpload(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	return store.GetWorkspaceUpload(ctx, req.token, req.scope, req.id, router.Param(r, "upload"))
}

func putWorkspaceUpload(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var part WorkspaceUploadPart
	if err := contract.DecodeUniqueJSONRequest(r, &part, contract.JSONRequestOptions{MaxBytes: workspaceReceiptLimit}); err != nil {
		return nil, err
	}
	return store.PutWorkspaceUpload(ctx, req.token, req.scope, req.id, router.Param(r, "upload"), part)
}

func discardWorkspaceUpload(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	id := router.Param(r, "upload")
	if err := store.discardWorkspaceUpload(ctx, req.token, req.scope, req.id, id); err != nil {
		return nil, err
	}
	return map[string]string{"id": id}, nil
}

func submitWorkspaceUpload(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	return store.SubmitWorkspaceUpload(ctx, req.token, req.scope, req.id, router.Param(r, "upload"))
}

func fetchWorkspaceUpload(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input workspaceUploadFetch
	if err := decodeOperation(r, &input); err != nil {
		return nil, err
	}
	return store.fetchWorkspaceUpload(ctx, req.token, req.scope, req.id, router.Param(r, "operation"), input)
}

func workspaceUploadHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	for _, route := range []struct{ key, name, status, description string }{
		{"POST " + workspaceUploadsRoute, "startWorkspaceUpload", "201", "Create a private version-bound file upload"},
		{"GET " + workspaceUploadItemRoute, "getWorkspaceUpload", "200", "Read the owned upload checkpoint or recover its submitted status"},
		{"PUT " + workspaceUploadItemRoute, "writeWorkspaceUploadPart", "200", "Append or replay a sealed upload part"},
		{"DELETE " + workspaceUploadItemRoute, "discardWorkspaceUpload", "200", "Discard an unsubmitted owned upload"},
		{"POST " + workspaceUploadItemRoute + "/submit", "submitWorkspaceUpload", "201", "Request approval for a completed upload"},
	} {
		hints[route.key] = operation(route.name, route.status, route.description, !strings.HasPrefix(route.key, "GET "))
	}
	discard := hints["DELETE "+workspaceUploadItemRoute]
	discard.Responses["409"] = openapi.Response{Description: "This upload already has an operation; repeat submit to retrieve it"}
	hints["DELETE "+workspaceUploadItemRoute] = discard
	fetch := operation("fetchWorkspaceUploadPart", "200", "Fetch an encrypted upload part for an approved site lease", true)
	fetch.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
	hints["POST "+workspaceUploadFetchRoute] = fetch
}
