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
const mysqlCatalogSegment = "mysql-catalog"

func registerDatabaseCatalog(app *core.App, store Store, segment string, mysql bool) error {
	base := connectorRoute + "/" + segment
	handlers := databaseCatalogHandlers{mysql: mysql}
	return errors.Join(
		app.Post(base+"/reads", handler(store, app.Logger(), http.StatusCreated, handlers.request)),
		app.Get(base+"/reads/:read", handler(store, app.Logger(), http.StatusOK, handlers.get)),
		app.Post(base+"/claim", handler(store, app.Logger(), http.StatusOK, handlers.claim)),
		app.Put(base+"/receipts/:read", handler(store, app.Logger(), http.StatusOK, handlers.settle)),
	)
}

type databaseCatalogHandlers struct{ mysql bool }

func (h databaseCatalogHandlers) request(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	var input databaseCatalogInput
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: 4096}); err != nil {
		return nil, err
	}
	if h.mysql {
		if input.View != "" {
			return nil, ErrInvalid
		}
		input.View = mysqlDatabasesView
	}
	if !input.valid() || (input.kind() == mysqlDatabasesView) != h.mysql {
		return nil, ErrInvalid
	}
	return store.requestDatabaseCatalog(ctx, req.token, req.scope, req.id, input)
}

func (h databaseCatalogHandlers) get(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	id := router.Param(r, "read")
	if r.URL.RawQuery != "" || r.ContentLength != 0 || !validConnectorPreflightLease(id) {
		return nil, ErrInvalid
	}
	return store.getDatabaseCatalog(ctx, req.token, req.scope, req.id, id, h.mysql)
}

func (h databaseCatalogHandlers) claim(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.ContentLength != 0 || h.mysql && r.URL.RawQuery != "" {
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
	return store.claimDatabaseCatalog(ctx, req.token, req.scope, req.id, access, h.mysql)
}

func (h databaseCatalogHandlers) settle(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	id := router.Param(r, "read")
	if r.URL.RawQuery != "" || !validConnectorPreflightLease(id) {
		return nil, ErrInvalid
	}
	var receipt databaseCatalogReceipt
	if err := contract.DecodeUniqueJSONRequest(r, &receipt, contract.JSONRequestOptions{MaxBytes: 128 << 10}); err != nil {
		return nil, err
	}
	if err := store.settleDatabaseCatalog(ctx, req.token, req.scope, req.id, id, receipt, h.mysql); err != nil {
		return nil, err
	}
	return map[string]string{"id": id}, nil
}

func databaseCatalogHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op, segment, engine string) {
	base := connectorRoute + "/" + segment
	for _, entry := range []struct {
		method, path, id, status, description string
		agent                                 bool
	}{
		{"POST", base + "/reads", "request" + engine + "CatalogPage", "201", "Request an on-demand " + engine + " database catalog page", false},
		{"GET", base + "/reads/:read", "get" + engine + "CatalogPage", "200", "Read the request owner's catalog page", false},
		{"POST", base + "/claim", "claim" + engine + "CatalogPage", "200", "Lease one " + engine + " catalog request to its registered connector", true},
		{"PUT", base + "/receipts/:read", "settle" + engine + "CatalogPage", "200", "Publish a scoped " + engine + " catalog page", true},
	} {
		op := operation(entry.id, entry.status, entry.description, entry.method != "GET")
		if entry.agent {
			op.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
		}
		switch entry.path {
		case base + "/reads":
			properties := map[string]openapi.Schema{"instance": openapi.String, "filter": openapi.String, "previous": openapi.String}
			if segment == postgresCatalogSegment {
				properties["view"] = openapi.String
				properties["database_oid"] = openapi.Integer
				properties["database_name"] = openapi.String
			}
			op.Body = &openapi.RequestBody{Required: true, Content: map[string]openapi.MediaType{
				"application/json": {Schema: openapi.Schema{Type: "object", Properties: properties}},
			}}
		case base + "/receipts/:read":
			op.Body = &openapi.RequestBody{Required: true, Content: map[string]openapi.MediaType{
				"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
					"lease": openapi.String, "status": openapi.String, "page": {Type: "object"},
				}}},
			}}
		}
		hints[entry.method+" "+entry.path] = op
	}
}
