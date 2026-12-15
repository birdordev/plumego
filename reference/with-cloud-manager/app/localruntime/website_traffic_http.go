package localruntime

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/core"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"
)

const websiteTrafficRoute = connectorRoute + "/website-traffic"
const websiteTrafficSiteRoute = websiteTrafficRoute + "/:site"
const websiteTrafficCursorRoute = websiteTrafficSiteRoute + "/cursor"
const websiteTrafficHealthRoute = websiteTrafficSiteRoute + "/health"

func registerWebsiteTrafficRoutes(app *core.App, store Store) error {
	return errors.Join(
		app.Get(websiteTrafficRoute, handler(store, app.Logger(), http.StatusOK, listTrafficSites)),
		app.Get(websiteTrafficSiteRoute, handler(store, app.Logger(), http.StatusOK, readTrafficHistory)),
		app.Get(websiteTrafficCursorRoute, handler(store, app.Logger(), http.StatusOK, readTrafficCursor)),
		app.Put(websiteTrafficCursorRoute, handler(store, app.Logger(), http.StatusOK, writeTrafficBatch)),
		app.Put(websiteTrafficHealthRoute, handler(store, app.Logger(), http.StatusOK, writeTrafficHealth)),
	)
}

func listTrafficSites(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	return store.ListWebsiteTraffic(ctx, req.token, req.scope, req.id)
}

func readTrafficHistory(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(values) > 2 || len(values["window"]) != 1 || r.ContentLength != 0 ||
		len(values) == 2 && (len(values["route"]) != 1 || values.Get("route") == "") {
		return nil, ErrInvalid
	}
	return store.websiteTrafficHistory(ctx, req.token, req.scope, req.id, router.Param(r, "site"), values.Get("window"), values.Get("route"))
}

func readTrafficCursor(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	return store.WebsiteTrafficCheckpoint(ctx, req.token, req.scope, req.id, router.Param(r, "site"))
}

func writeTrafficBatch(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var batch WebsiteTrafficBatch
	if err := contract.DecodeUniqueJSONRequest(r, &batch, contract.JSONRequestOptions{MaxBytes: 128 << 10}); err != nil {
		return nil, err
	}
	return store.RecordWebsiteTraffic(ctx, req.token, req.scope, req.id, router.Param(r, "site"), batch)
}

func writeTrafficHealth(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input WebsiteTrafficHealthInput
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: 1024}); err != nil {
		return nil, err
	}
	return store.recordWebsiteTrafficHealth(ctx, req.token, req.scope, req.id, router.Param(r, "site"), input)
}

func websiteTrafficHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	hints["GET "+websiteTrafficRoute] = operation("listWebsiteTrafficSites", "200", "List website traffic sources for the connector", false)
	history := operation("readWebsiteTrafficHistory", "200", "Read bounded website traffic trends and route totals", false)
	history.Params = append(history.Params, openapi.Param{Name: "window", In: "query", Required: true, Schema: openapi.String, Description: "1h, 24h, 7d, 30d or 90d. The last two return UTC daily buckets."})
	history.Params = append(history.Params, openapi.Param{Name: "route", In: "query", Schema: openapi.String, Description: "Optional configured route label for trend, totals and latency. Route ranking remains site-wide."})
	hints["GET "+websiteTrafficSiteRoute] = history
	checkpoint := operation("readWebsiteTrafficCursor", "200", "Read the current log checkpoint for the bound agent", false)
	checkpoint.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
	hints["GET "+websiteTrafficCursorRoute] = checkpoint
	batch := operation("publishWebsiteTrafficBatch", "200", "Commit the log checkpoint and deduplicated traffic counters", true)
	batch.Security = checkpoint.Security
	batch.Body = &openapi.RequestBody{Required: true, Content: map[string]openapi.MediaType{
		"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"after": openapi.Integer, "format": openapi.String, "cursor": {Type: "object"},
			"buckets": {Type: "array", Items: &openapi.Schema{Type: "object"}},
			"rule_blocks": {Type: "array", Items: &openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
				"minute": {Type: "string", Format: "date-time"}, "rule": openapi.String, "blocks": openapi.Integer,
			}}},
		}}},
	}}
	hints["PUT "+websiteTrafficCursorRoute] = batch
	health := operation("publishWebsiteTrafficHealth", "200", "Record the bound agent's access-log collection health", true)
	health.Security = checkpoint.Security
	health.Body = &openapi.RequestBody{Required: true, Content: map[string]openapi.MediaType{
		"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"at": {Type: "string", Format: "date-time"}, "format": openapi.String, "readable": {Type: "boolean"},
		}}},
	}}
	hints["PUT "+websiteTrafficHealthRoute] = health
}
