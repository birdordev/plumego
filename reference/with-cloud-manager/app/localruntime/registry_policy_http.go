package localruntime

import (
	"context"
	"net/http"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/x/openapi"
)

const registryPolicyRoute = connectorRoute + "/registry-settings"

func readRegistryPolicy(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	return store.registrySettings(ctx, req.token, req.scope, req.id)
}

func updateRegistryPolicy(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var change registryPolicyChange
	if err := contract.DecodeUniqueJSONRequest(r, &change, contract.JSONRequestOptions{MaxBytes: 2048}); err != nil {
		return nil, err
	}
	return store.changeRegistryPolicy(ctx, req.token, req.scope, req.id, change)
}

func registryPolicyBody() *openapi.RequestBody {
	return &openapi.RequestBody{Required: true, Description: "Specify the registry, pause state, and current policy revision", Content: map[string]openapi.MediaType{
		"application/json": {Schema: openapi.Schema{Type: "object",
			Properties: map[string]openapi.Schema{"registry": openapi.String, "paused": {Type: "boolean"}, "revision": openapi.Integer}}},
	}}
}
