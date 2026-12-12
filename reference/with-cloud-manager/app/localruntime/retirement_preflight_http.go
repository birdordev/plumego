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

const retirementTargetsRoute = connectorRoute + "/retirement-targets"
const retirementPreflightRoute = connectorRoute + "/retirement-preflights"
const retirementPreflightItem = retirementPreflightRoute + "/:preflight"
const retirementClaimRoute = connectorRoute + "/retirement-preflight-claim"

func registerRetirementPreflights(app *core.App, store Store) error {
	return errors.Join(
		app.Get(retirementTargetsRoute, handler(store, app.Logger(), http.StatusOK, listRetirementTargets)),
		app.Post(retirementPreflightRoute, handler(store, app.Logger(), http.StatusCreated, requestRetirementPreflight)),
		app.Get(retirementPreflightItem, handler(store, app.Logger(), http.StatusOK, getRetirementPreflight)),
		app.Post(retirementPreflightItem+"/submit", handler(store, app.Logger(), http.StatusCreated, submitRetirementPreflight)),
		app.Post(retirementClaimRoute, handler(store, app.Logger(), http.StatusOK, claimRetirementPreflight)),
		app.Put(retirementPreflightItem+"/receipt", handler(store, app.Logger(), http.StatusOK, settleRetirementPreflight)),
	)
}

func listRetirementTargets(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	return retirementPreflights().catalogFor(ctx, store, req.token, req.scope, req.id)
}

func requestRetirementPreflight(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input RetirementPreflightInput
	if err := decodeOperation(r, &input); err != nil {
		return nil, err
	}
	return retirementPreflights().request(ctx, store, req.token, req.scope, req.id, input)
}

func getRetirementPreflight(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	id := router.Param(r, "preflight")
	if !workspaceJobID.MatchString(id) || r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	return retirementPreflights().get(ctx, store, req.token, req.scope, req.id, id)
}

func submitRetirementPreflight(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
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
	return retirementPreflights().submit(ctx, store, req.token, req.scope, req.id, id, input.SHA256)
}

func claimRetirementPreflight(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input RetirementTargets
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: MaxReportBytes}); err != nil {
		return nil, err
	}
	return retirementPreflights().claim(ctx, store, req.token, req.scope, req.id, input)
}

func settleRetirementPreflight(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	id := router.Param(r, "preflight")
	if !workspaceJobID.MatchString(id) || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var receipt connectorPreflightReceipt
	if err := contract.DecodeUniqueJSONRequest(r, &receipt, contract.JSONRequestOptions{MaxBytes: localOperationPlanLimit}); err != nil {
		return nil, err
	}
	if err := retirementPreflights().settle(ctx, store, req.token, req.scope, req.id, id, receipt); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}

func retirementPreflightHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	for _, spec := range []struct {
		method, route, id, status, description string
		required                               []string
		agent                                  bool
	}{
		{"GET", retirementTargetsRoute, "listRetirementPreflightTargets", "200", "List targets registered by a fresh connector for site retirement", nil, false},
		{"POST", retirementPreflightRoute, "requestRetirementPreflight", "201", "Request a read-only check of a registered site and chosen recovery point", []string{"id", "profile", "generation", "recovery_point", "recovery_sha256", "protect_until"}, false},
		{"GET", retirementPreflightItem, "getRetirementPreflight", "200", "Read the preflight of the current requester", nil, false},
		{"POST", retirementPreflightItem + "/submit", "submitRetirementPreflight", "201", "Submit the exact preflight plan for independent approval", []string{"sha256"}, false},
		{"POST", retirementClaimRoute, "claimRetirementPreflight", "200", "Publish available targets and lease a read-only preflight", nil, true},
		{"PUT", retirementPreflightItem + "/receipt", "settleRetirementPreflight", "200", "Settle a leased site retirement preflight", []string{"lease", "status"}, true},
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
