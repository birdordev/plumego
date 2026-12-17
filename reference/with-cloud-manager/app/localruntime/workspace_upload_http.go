package localruntime

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/core"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/delivery"
)

const workspaceUploadsRoute = workspaceRoot + "/uploads"
const workspaceUploadItemRoute = workspaceUploadsRoute + "/:upload"
const workspaceUploadFetchRoute = operationItemRoute + "/workspace-upload"

func registerWorkspaceUploads(app *core.App, store Store) error {
	return errors.Join(
		app.Post(workspaceQueueRoute, handler(store, app.Logger(), http.StatusOK, queueWorkspaceUploads)),
		app.Get(workspaceUploadsRoute, handler(store, app.Logger(), http.StatusOK, listWorkspaceUploads)),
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

type uploadDiscardCondition struct {
	offset  int64
	expires time.Time
	missing bool
}

func parseUploadDiscardCondition(raw string) (*uploadDiscardCondition, error) {
	if raw == "" {
		return nil, nil
	}
	values, err := url.ParseQuery(raw)
	if err != nil || len(values) != 1 || len(values["checkpoint"]) != 1 {
		return nil, ErrInvalid
	}
	value := values.Get("checkpoint")
	if value == "missing" {
		return &uploadDiscardCondition{missing: true}, nil
	}
	position, deadline, ok := strings.Cut(value, "@")
	offset, err := strconv.ParseInt(position, 10, 64)
	if !ok || err != nil || offset < 0 || offset > delivery.WorkspaceUploadLimit || strconv.FormatInt(offset, 10) != position {
		return nil, ErrInvalid
	}
	expires, err := time.Parse(time.RFC3339Nano, deadline)
	if err != nil || expires.IsZero() {
		return nil, ErrInvalid
	}
	return &uploadDiscardCondition{offset: offset, expires: expires}, nil
}

func discardWorkspaceUpload(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	condition, err := parseUploadDiscardCondition(r.URL.RawQuery)
	if err != nil || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	id := router.Param(r, "upload")
	if err := store.discardWorkspaceUpload(ctx, req.token, req.scope, req.id, id, condition); err != nil {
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
		{"POST " + workspaceQueueRoute, "queueWorkspaceUploads", "200", "Register up to 20 owned upload manifests without reserving transfer capacity"},
		{"POST " + workspaceUploadsRoute, "startWorkspaceUpload", "201", "Create a private version-bound file upload"},
		{"GET " + workspaceUploadItemRoute, "getWorkspaceUpload", "200", "Read the owned upload checkpoint or recover its submitted status"},
		{"PUT " + workspaceUploadItemRoute, "writeWorkspaceUploadPart", "200", "Append or replay a sealed upload part"},
		{"DELETE " + workspaceUploadItemRoute, "discardWorkspaceUpload", "200", "Discard an unsubmitted owned upload"},
		{"POST " + workspaceUploadItemRoute + "/submit", "submitWorkspaceUpload", "201", "Request approval for a completed upload"},
	} {
		hints[route.key] = operation(route.name, route.status, route.description, !strings.HasPrefix(route.key, "GET "))
	}
	list := operation("listWorkspaceUploads", "200", "List unsubmitted uploads owned by the current workspace writer", false)
	for _, name := range []string{"workspace", "generation"} {
		list.Params = append(list.Params, openapi.Param{Name: name, In: "query", Required: true, Schema: openapi.String})
	}
	hints["GET "+workspaceUploadsRoute] = list
	discard := hints["DELETE "+workspaceUploadItemRoute]
	discard.Params = append(discard.Params, openapi.Param{Name: "checkpoint", In: "query",
		Description: "Require missing or next_offset@expires_at from the observed draft (RFC3339 with full precision)",
		Schema:      openapi.Schema{Type: "string"}})
	discard.Responses["409"] = openapi.Response{Description: "Upload submitted or checkpoint changed. Refresh before retrying."}
	hints["DELETE "+workspaceUploadItemRoute] = discard
	fetch := operation("fetchWorkspaceUploadPart", "200", "Fetch an encrypted upload part for an approved site lease", true)
	fetch.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
	hints["POST "+workspaceUploadFetchRoute] = fetch
}
