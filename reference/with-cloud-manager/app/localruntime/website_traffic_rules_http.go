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

const websiteRuleSourcesRoute = "/v1/tenants/:tenant/projects/:project/alert-rule-sources/website-traffic"

const websiteTrafficRulesRoute = websiteTrafficSiteRoute + "/rules"

func registerWebsiteTrafficRules(app *core.App, store Store) error {
	return errors.Join(
		app.Get(websiteRuleSourcesRoute, handler(store, app.Logger(), http.StatusOK, listWebsiteRuleSources)),
		app.Get(websiteTrafficRulesRoute, handler(store, app.Logger(), http.StatusOK, readWebsiteTrafficRules)),
		app.Put(websiteTrafficRulesRoute+"/:metric", handler(store, app.Logger(), http.StatusOK, saveWebsiteTrafficRule)),
	)
}

func listWebsiteRuleSources(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	values, err := containerQueryValues(r, "connector", "after")
	if err != nil || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		return nil, ErrInvalid
	}
	return store.websiteRuleSources(ctx, req.token, req.scope, values.Get("connector"), values.Get("after"))
}

type websiteTrafficRuleList struct {
	Items []WebsiteTrafficRule `json:"items"`
}

func readWebsiteTrafficRules(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	items, err := store.WebsiteTrafficRules(ctx, req.token, req.scope, req.id, router.Param(r, "site"))
	return websiteTrafficRuleList{Items: items}, err
}

func saveWebsiteTrafficRule(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input WebsiteTrafficRuleInput
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: 2048}); err != nil {
		return nil, err
	}
	return store.SetWebsiteTrafficRule(ctx, req.token, req.scope, req.id, router.Param(r, "site"), router.Param(r, "metric"), input)
}

func websiteTrafficRuleHints(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	catalog := operation("listProjectWebsiteAlertRuleSources", "200", "List active website rule sources in the project as an administrator", false)
	catalog.Params = append(catalog.Params,
		openapi.Param{Name: "connector", In: "query", Schema: openapi.String, Description: "Limit results to this connector"},
		openapi.Param{Name: "after", In: "query", Schema: openapi.String, Description: "Next cursor returned by the previous page"})
	hints["GET "+websiteRuleSourcesRoute] = catalog
	hints["GET "+websiteTrafficRulesRoute] = operation("listWebsiteTrafficRules", "200", "List the website traffic thresholds for this source", false)
	update := operation("saveWebsiteTrafficRule", "200", "Save a revision-checked website traffic rule as a project administrator", true)
	update.Body = &openapi.RequestBody{Required: true, Description: "Provide the current revision (zero for creation) and all rule settings.", Content: map[string]openapi.MediaType{
		"application/json": {Schema: openapi.Schema{Type: "object",
			Properties: map[string]openapi.Schema{
				"after": openapi.Integer, "enabled": {Type: "boolean"}, "window_minutes": openapi.Integer,
				"minimum_requests": openapi.Integer, "threshold_bp": openapi.Integer,
			},
		}},
	}}
	hints["PUT "+websiteTrafficRulesRoute+"/:metric"] = update
}
