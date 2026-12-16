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

const postgresCatalogSegment = "postgres-catalog"
const postgresCatalogReadsRoute = connectorRoute + "/" + postgresCatalogSegment + "/reads"
const postgresCatalogClaimRoute = connectorRoute + "/" + postgresCatalogSegment + "/claim"
const postgresCatalogReceiptRoute = connectorRoute + "/" + postgresCatalogSegment + "/receipts/:read"

func registerPostgresCatalog(app *core.App, store Store) error {
	return errors.Join(
		app.Post(postgresCatalogReadsRoute, handler(store, app.Logger(), http.StatusCreated, requestPostgresCatalog)),
		app.Get(postgresCatalogReadsRoute+"/:read", handler(store, app.Logger(), http.StatusOK, getPostgresCatalog)),
		app.Post(postgresCatalogClaimRoute, handler(store, app.Logger(), http.StatusOK, claimPostgresCatalog)),
		app.Put(postgresCatalogReceiptRoute, handler(store, app.Logger(), http.StatusOK, settlePostgresCatalog)),
	)
}

func requestPostgresCatalog(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	var input postgresCatalogInput
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: 4096}); err != nil {
		return nil, err
	}
	if !input.valid() {
		return nil, ErrInvalid
	}
	return store.requestPostgresCatalog(ctx, req.token, req.scope, req.id, input)
}

func getPostgresCatalog(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	id := router.Param(r, "read")
	if r.URL.RawQuery != "" || r.ContentLength != 0 || !validConnectorPreflightLease(id) {
		return nil, ErrInvalid
	}
	return store.getPostgresCatalog(ctx, req.token, req.scope, req.id, id)
}

func claimPostgresCatalog(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	var access int
	switch r.URL.RawQuery {
	case "":
	case "access=1":
		access = 1
	case "access=2":
		access = 2
	default:
		return nil, ErrInvalid
	}
	return store.claimPostgresCatalog(ctx, req.token, req.scope, req.id, access)
}

func settlePostgresCatalog(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	id := router.Param(r, "read")
	if r.URL.RawQuery != "" || !validConnectorPreflightLease(id) {
		return nil, ErrInvalid
	}
	var receipt postgresCatalogReceipt
	if err := contract.DecodeUniqueJSONRequest(r, &receipt, contract.JSONRequestOptions{MaxBytes: 128 << 10}); err != nil {
		return nil, err
	}
	if err := store.settlePostgresCatalog(ctx, req.token, req.scope, req.id, id, receipt); err != nil {
		return nil, err
	}
	return map[string]string{"id": id}, nil
}

func postgresCatalogHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	for _, entry := range []struct {
		method, path, id, status, description string
		agent                                 bool
	}{
		{"POST", postgresCatalogReadsRoute, "requestPostgresCatalogPage", "201", "Request an on-demand PostgreSQL database catalog page", false},
		{"GET", postgresCatalogReadsRoute + "/:read", "getPostgresCatalogPage", "200", "Read the request owner's catalog page", false},
		{"POST", postgresCatalogClaimRoute, "claimPostgresCatalogPage", "200", "Lease one PostgreSQL catalog request to its registered connector", true},
		{"PUT", postgresCatalogReceiptRoute, "settlePostgresCatalogPage", "200", "Publish a scoped PostgreSQL catalog page", true},
	} {
		op := operation(entry.id, entry.status, entry.description, entry.method != "GET")
		if entry.agent {
			op.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
		}
		switch entry.id {
		case "requestPostgresCatalogPage":
			op.Body = &openapi.RequestBody{Required: true, Content: map[string]openapi.MediaType{
				"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
					"instance": openapi.String, "filter": openapi.String, "previous": openapi.String,
					"view": openapi.String, "database_oid": openapi.Integer, "database_name": openapi.String,
				}}},
			}}
		case "settlePostgresCatalogPage":
			op.Body = &openapi.RequestBody{Required: true, Content: map[string]openapi.MediaType{
				"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
					"lease": openapi.String, "status": openapi.String, "page": {Type: "object"},
				}}},
			}}
		}
		hints[entry.method+" "+entry.path] = op
	}
}
