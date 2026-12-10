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

const operationRoute = connectorRoute + "/operations"
const operationItemRoute = operationRoute + "/:operation"
const operationClaimRoute = connectorRoute + "/operation-claim"

func registerOperations(app *core.App, store Store) error {
	return errors.Join(
		app.Get(operationRoute, handler(store, app.Logger(), http.StatusOK, listOperations)),
		app.Post(operationRoute, handler(store, app.Logger(), http.StatusCreated, submitOperation)),
		app.Get(operationItemRoute, handler(store, app.Logger(), http.StatusOK, getOperation)),
		app.Put(operationItemRoute+"/review", handler(store, app.Logger(), http.StatusOK, reviewOperation)),
		app.Post(operationClaimRoute, handler(store, app.Logger(), http.StatusOK, claimOperation)),
		app.Post(operationItemRoute+"/authorize", handler(store, app.Logger(), http.StatusOK, authorizeOperation)),
		app.Put(operationItemRoute+"/receipt", handler(store, app.Logger(), http.StatusOK, recordReceipt)),
	)
}

func submitOperation(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input OperationInput
	if err := decodeOperation(r, &input); err != nil {
		return nil, err
	}
	return store.SubmitOperation(ctx, req.token, req.scope, req.id, input)
}

func getOperation(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key := router.Param(r, "operation")
	if !validLabel.MatchString(key) || r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	return store.GetOperation(ctx, req.token, req.scope, req.id, key)
}

func reviewOperation(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key := router.Param(r, "operation")
	if !validLabel.MatchString(key) || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var review OperationReview
	if err := decodeOperation(r, &review); err != nil {
		return nil, err
	}
	return store.ReviewOperation(ctx, req.token, req.scope, req.id, key, review)
}

func claimOperation(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	return store.ClaimOperation(ctx, req.token, req.scope, req.id)
}

func authorizeOperation(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key := router.Param(r, "operation")
	if !validLabel.MatchString(key) || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input struct {
		SHA256 string `json:"sha256"`
	}
	if err := decodeOperation(r, &input); err != nil {
		return nil, err
	}
	return store.AuthorizeOperation(ctx, req.token, req.scope, req.id, key, input.SHA256)
}

func recordReceipt(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key := router.Param(r, "operation")
	if !validLabel.MatchString(key) || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var receipt OperationReceipt
	if err := decodeOperation(r, &receipt); err != nil {
		return nil, err
	}
	return store.RecordOperation(ctx, req.token, req.scope, req.id, key, receipt)
}

func decodeOperation(r *http.Request, dst any) error {
	return contract.DecodeUniqueJSONRequest(r, dst, contract.JSONRequestOptions{MaxBytes: 4096})
}

func operationHints(hints map[string]openapi.Op, makeOp func(string, string, string, bool) openapi.Op) {
	for _, route := range []struct {
		key, id, status, description string
		write, agent                 bool
		body                         []string
	}{
		{"GET " + operationRoute, "listLocalOperations", "200", "List local operation plans and receipts", false, false, nil},
		{"POST " + operationRoute, "requestLocalOperation", "201", "Register an immutable local execution plan", true, false, []string{"id", "plan"}},
		{"GET " + operationItemRoute, "getLocalOperation", "200", "Read a local operation and its receipt", false, false, nil},
		{"PUT " + operationItemRoute + "/review", "reviewLocalOperation", "200", "Approve or cancel a local execution plan", true, false, []string{"sha256", "action"}},
		{"POST " + operationClaimRoute, "claimLocalOperation", "200", "Claim an approved operation once or recover it in observation mode", true, true, nil},
		{"POST " + operationItemRoute + "/authorize", "authorizeLocalOperationWrite", "200", "Recheck operation ownership, approval and recovery fence before native dispatch", true, true, []string{"sha256"}},
		{"PUT " + operationItemRoute + "/receipt", "recordLocalOperationReceipt", "200", "Record the observed outcome of a local operation", true, true, []string{"sha256", "status", "state"}},
	} {
		op := makeOp(route.id, route.status, route.description, route.write)
		op.Responses["400"] = openapi.Response{Description: "Invalid local operation request"}
		op.Responses["404"] = openapi.Response{Description: "Unknown operation or connector"}
		if route.id == "listLocalOperations" {
			op.Params = append(op.Params, openapi.Param{Name: "after", In: "query", Schema: openapi.String})
		}
		if route.agent {
			op.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
		}
		if len(route.body) > 0 {
			properties := make(map[string]openapi.Schema, len(route.body))
			for _, name := range route.body {
				properties[name] = openapi.String
			}
			if _, exists := properties["plan"]; exists {
				properties["plan"] = openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
					"kind": openapi.String, "target": openapi.String, "resource": openapi.String, "action": openapi.String,
					"sha256": openapi.String, "version": openapi.String, "artifact_sha256": openapi.String, "baseline_sha256": openapi.String,
				}}
			}
			op.Body = &openapi.RequestBody{Required: true, Content: map[string]openapi.MediaType{
				"application/json": {Schema: openapi.Schema{Type: "object", Properties: properties}},
			}}
		}
		hints[route.key] = op
	}
}
