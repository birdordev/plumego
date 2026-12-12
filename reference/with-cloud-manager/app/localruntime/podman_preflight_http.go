package localruntime

import (
	"context"
	"errors"
	"net/http"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/core"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
)

const podmanTargetsRoute = connectorRoute + "/podman-targets"
const podmanPreflightRoute = connectorRoute + "/podman-preflights"
const podmanPreflightItem = podmanPreflightRoute + "/:preflight"
const podmanClaimRoute = connectorRoute + "/podman-preflight-claim"

func registerPodmanPreflights(app *core.App, store Store) error {
	return errors.Join(
		app.Get(podmanTargetsRoute, handler(store, app.Logger(), http.StatusOK, listPodmanTargets)),
		app.Post(podmanPreflightRoute, handler(store, app.Logger(), http.StatusCreated, requestPodmanPreflight)),
		app.Get(podmanPreflightItem, handler(store, app.Logger(), http.StatusOK, getPodmanPreflight)),
		app.Post(podmanPreflightItem+"/submit", handler(store, app.Logger(), http.StatusCreated, submitPodmanPreflight)),
		app.Post(podmanClaimRoute, handler(store, app.Logger(), http.StatusOK, claimPodmanPreflight)),
		app.Put(podmanPreflightItem+"/receipt", handler(store, app.Logger(), http.StatusOK, settlePodmanPreflight)),
	)
}

func listPodmanTargets(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	return podmanPreflights().catalogFor(ctx, store, req.token, req.scope, req.id)
}

func requestPodmanPreflight(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input PodmanPreflightInput
	if err := decodeOperation(r, &input); err != nil {
		return nil, err
	}
	return podmanPreflights().request(ctx, store, req.token, req.scope, req.id, input)
}

func getPodmanPreflight(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	id := router.Param(r, "preflight")
	if !workspaceJobID.MatchString(id) || r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	return podmanPreflights().get(ctx, store, req.token, req.scope, req.id, id)
}

func submitPodmanPreflight(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	id := router.Param(r, "preflight")
	if !workspaceJobID.MatchString(id) || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input struct {
		SHA256 string `json:"sha256"`
	}
	if err := decodeOperation(r, &input); err != nil {
		return nil, err
	}
	if !validSHA(input.SHA256) {
		return nil, ErrInvalid
	}
	return podmanPreflights().submit(ctx, store, req.token, req.scope, req.id, id, input.SHA256)
}

func claimPodmanPreflight(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input PodmanTargets
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: 48 << 10}); err != nil {
		return nil, err
	}
	return podmanPreflights().claim(ctx, store, req.token, req.scope, req.id, input)
}

func settlePodmanPreflight(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	id := router.Param(r, "preflight")
	if !workspaceJobID.MatchString(id) || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var receipt connectorPreflightReceipt
	if err := decodeOperation(r, &receipt); err != nil {
		return nil, err
	}
	if err := podmanPreflights().settle(ctx, store, req.token, req.scope, req.id, id, receipt); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}

func podmanPreflightHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	for _, spec := range []struct {
		method, route, id, status, description string
		required                               []string
		agent                                  bool
	}{
		{"GET", podmanTargetsRoute, "listPodmanPreflightTargets", "200", "List targets registered by a fresh connector for Podman preflight", nil, false},
		{"POST", podmanPreflightRoute, "requestPodmanPreflight", "201", "Request a read-only check of an approved Podman target", []string{"id", "profile", "generation", "action", "resource"}, false},
		{"GET", podmanPreflightItem, "getPodmanPreflight", "200", "Read the preflight of the current requester", nil, false},
		{"POST", podmanPreflightItem + "/submit", "submitPodmanPreflight", "201", "Submit the exact preflight plan for independent approval", []string{"sha256"}, false},
		{"POST", podmanClaimRoute, "claimPodmanPreflight", "200", "Publish available targets and lease a read-only preflight", nil, true},
		{"PUT", podmanPreflightItem + "/receipt", "settlePodmanPreflight", "200", "Settle a leased Podman preflight", []string{"lease", "status"}, true},
	} {
		op := operation(spec.id, spec.status, spec.description, spec.method != "GET")
		if spec.agent {
			op.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
		}
		if spec.method != "GET" {
			op.Body = transport.ServiceCatalogBody(spec.required, true)
		}
		op.Responses["400"] = openapi.Response{Description: "Invalid target, plan or request"}
		op.Responses["404"] = openapi.Response{Description: "Connector or active preflight unavailable to the requester"}
		op.Responses["409"] = openapi.Response{Description: "Stale, changed or ineligible preflight"}
		hints[spec.method+" "+spec.route] = op
	}
}
