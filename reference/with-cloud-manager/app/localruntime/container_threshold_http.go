package localruntime

import (
	"context"
	"net/http"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
)

const containerThresholdRoute = containerEngineRoute + "/threshold-rules"
const containerThresholdGroupRoute = containerThresholdRoute + "/:group"

func listContainerThresholds(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key, err := containerRequest(r, req)
	if err != nil || r.URL.RawQuery != "" || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		return nil, ErrInvalid
	}
	return store.containerThresholds(ctx, req.token, key)
}

func putContainerThreshold(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key, err := containerRequest(r, req)
	group := router.Param(r, "group")
	revision, valid := transport.MinimumAccountRevision(r, 0)
	if err != nil || !valid || !validContainerThresholdGroup(group) || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input containerThresholdInput
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: 1024}); err != nil {
		return nil, err
	}
	if !input.valid() {
		return nil, ErrInvalid
	}
	return store.saveContainerThreshold(ctx, req.token, key, group, revision, input)
}

func deleteContainerThreshold(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key, err := containerRequest(r, req)
	group := router.Param(r, "group")
	revision, valid := transport.AccountRevision(r)
	if err != nil || !valid || !validContainerThresholdGroup(group) || r.URL.RawQuery != "" ||
		r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		return nil, ErrInvalid
	}
	if err := store.deleteContainerThreshold(ctx, req.token, key, group, revision); err != nil {
		return nil, err
	}
	return map[string]string{"group": group}, nil
}

func containerThresholdHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	hints["GET "+containerThresholdRoute] = operation("listContainerGroupThresholds", "200", "Read the engine's alert thresholds and observed Compose projects", false)
	for _, item := range []struct{ method, id, description string }{
		{"PUT", "saveContainerGroupThreshold", "Save a revision-checked container group threshold"},
		{"DELETE", "deleteContainerGroupThreshold", "Remove a revision-checked container group threshold"},
	} {
		op := operation(item.id, "200", item.description, true)
		op.Params = append(op.Params, openapi.Param{Name: "If-Match", In: "header", Required: true, Schema: openapi.String,
			Description: "Quoted current revision. Use quoted zero when creating a rule."})
		op.Responses["400"] = openapi.Response{Description: "Invalid group, revision or threshold"}
		op.Responses["404"] = openapi.Response{Description: "Unknown monitoring source"}
		op.Responses["409"] = openapi.Response{Description: "Revision changed, source revoked or rule capacity reached"}
		if item.method == "PUT" {
			op.Body = &openapi.RequestBody{Required: true, Description: "Provide enabled, minimum_containers and duration_minutes.", Content: map[string]openapi.MediaType{
				"application/json": {Schema: openapi.Schema{Type: "object",
					Properties: map[string]openapi.Schema{"enabled": openapi.Boolean, "minimum_containers": openapi.Integer, "duration_minutes": openapi.Integer}}},
			}}
		}
		hints[item.method+" "+containerThresholdGroupRoute] = op
	}
}
