package localruntime

import (
	"context"
	"errors"
	"net/http"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/core"
	"github.com/birdordev/plumego/x/openapi"
)

const workspaceUploadQuotaRoute = "/v1/tenants/:tenant/projects/:project/file-workspace-upload-quota"

func registerWorkspaceUploadQuota(app *core.App, store Store) error {
	return errors.Join(
		app.Post(workspaceUploadQuotaRoute+"/prune", handler(store, app.Logger(), http.StatusOK, pruneProjectUploads)),
		app.Get(workspaceUploadQuotaRoute, handler(store, app.Logger(), http.StatusOK, getWorkspaceUploadQuota)),
		app.Put(workspaceUploadQuotaRoute, handler(store, app.Logger(), http.StatusOK, putWorkspaceUploadQuota)),
	)
}

func getWorkspaceUploadQuota(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if (r.URL.RawQuery != "" && r.URL.RawQuery != "details=1") || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	return store.workspaceUploadQuota(ctx, req.token, req.scope, r.URL.RawQuery == "details=1")
}

func putWorkspaceUploadQuota(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var change workspaceUploadQuotaChange
	if err := contract.DecodeUniqueJSONRequest(r, &change, contract.JSONRequestOptions{MaxBytes: 1024}); err != nil {
		return nil, err
	}
	return store.changeWorkspaceUploadQuota(ctx, req.token, req.scope, change)
}

func workspaceUploadQuotaHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	read := operation("getWorkspaceUploadQuota", "200", "Read project upload limits and reservations", false)
	read.Params = append(read.Params, openapi.Param{Name: "details", In: "query", Description: "Set to 1 to include queue and reclaimable reservation counts", Schema: openapi.Integer})
	hints["GET "+workspaceUploadQuotaRoute] = read
	hints["POST "+workspaceUploadQuotaRoute+"/prune"] = operation("pruneProjectUploads", "200", "Clean expired upload records and terminal upload parts", true)
	update := operation("putWorkspaceUploadQuota", "200", "Change limits for new upload reservations", true)
	update.Body = &openapi.RequestBody{Required: true, Description: "Specify revision, session_limit, and byte_limit; zero pauses new reservations",
		Content: map[string]openapi.MediaType{
			"application/json": {Schema: openapi.Schema{Type: "object",
				Properties: map[string]openapi.Schema{"revision": openapi.Integer, "byte_limit": openapi.Integer, "session_limit": openapi.Integer}}},
		}}
	hints["PUT "+workspaceUploadQuotaRoute] = update
}
