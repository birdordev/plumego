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

const hostThresholdSourcesRoute = "/v1/tenants/:tenant/projects/:project/alert-rule-sources/linux-hosts"
const hostThresholdRulesRoute = connectorRoute + "/host-threshold-rules"

func registerHostThresholdRules(app *core.App, store Store) error {
	return errors.Join(
		app.Get(hostThresholdSourcesRoute, handler(store, app.Logger(), http.StatusOK, listHostThresholdSources)),
		app.Get(hostThresholdRulesRoute, handler(store, app.Logger(), http.StatusOK, readHostThresholdRules)),
		app.Get(hostThresholdRulesRoute+"/details", handler(store, app.Logger(), http.StatusOK, readHostDetailThresholdRules)),
		app.Get(hostThresholdRulesRoute+"/pressure", handler(store, app.Logger(), http.StatusOK, readHostPressureThresholdRules)),
		app.Put(hostThresholdRulesRoute+"/:metric", handler(store, app.Logger(), http.StatusOK, saveHostThresholdRule)),
	)
}

func listHostThresholdSources(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	values, err := containerQueryValues(r, "after")
	if err != nil || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		return nil, ErrInvalid
	}
	return store.hostThresholdSources(ctx, req.token, req.scope, values.Get("after"))
}

type hostThresholdRuleList struct {
	Items []HostThresholdRule `json:"items"`
}

func readHostThresholdRules(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	return readHostThresholdRuleFamily(ctx, store, r, req, hostThresholdTable)
}

func readHostDetailThresholdRules(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	return readHostThresholdRuleFamily(ctx, store, r, req, hostDetailThresholdTable)
}

func readHostPressureThresholdRules(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	return readHostThresholdRuleFamily(ctx, store, r, req, hostPressureThresholdTable)
}

func readHostThresholdRuleFamily(ctx context.Context, store Store, r *http.Request, req request, table string) (any, error) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		return nil, ErrInvalid
	}
	items, err := store.hostThresholdRules(ctx, req.token, req.scope, req.id, table)
	return hostThresholdRuleList{Items: items}, err
}

func saveHostThresholdRule(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input HostThresholdRuleInput
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: 2048}); err != nil {
		return nil, err
	}
	return store.setHostThresholdRule(ctx, req.token, req.scope, req.id, router.Param(r, "metric"), input)
}

func hostThresholdRuleHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	catalog := operation("listProjectHostThresholdSources", "200", "List active Linux host alert sources as a project administrator", false)
	catalog.Params = append(catalog.Params, openapi.Param{
		Name: "after", In: "query", Schema: openapi.String, Description: "Next cursor returned by the previous page",
	})
	hints["GET "+hostThresholdSourcesRoute] = catalog
	hints["GET "+hostThresholdRulesRoute] = operation("listHostThresholdRules", "200", "List the connector's Linux host thresholds and their bound host identity", false)
	hints["GET "+hostThresholdRulesRoute+"/details"] = operation("listHostDetailThresholdRules", "200", "List disk I/O, network drops, inode and swap threshold rules", false)
	hints["GET "+hostThresholdRulesRoute+"/pressure"] = operation("listHostPressureThresholdRules", "200", "List Linux CPU, memory and I/O pressure threshold rules", false)
	update := operation("saveHostThresholdRule", "200", "Save a revision-checked Linux host threshold as a project administrator", true)
	update.Body = &openapi.RequestBody{Required: true, Description: "Provide the observed resource ID, current revision (zero for creation), and threshold settings.", Content: map[string]openapi.MediaType{
		"application/json": {Schema: openapi.Schema{Type: "object",
			Properties: map[string]openapi.Schema{
				"resource": openapi.String, "after": openapi.Integer, "enabled": {Type: "boolean"},
				"window_minutes": openapi.Integer, "threshold": openapi.Integer,
			},
		}},
	}}
	hints["PUT "+hostThresholdRulesRoute+"/:metric"] = update
}
