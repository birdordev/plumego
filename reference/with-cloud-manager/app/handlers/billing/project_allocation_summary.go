package billinghttp

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/internal/billing"
	"with-cloud-manager/internal/identity"
)

const ProjectAllocationSummaryRoute = "/v1/tenants/:tenant/projects/:project/billing/allocation-summary"

func ProjectAllocationSummaryHandler(store billing.Store, logger plumelog.StructuredLogger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, ok := transport.RequestCredential(r)
		if !ok {
			transport.WriteAccountError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		query, err := ProjectAllocationSummaryQuery(router.Param(r, "tenant"), router.Param(r, "project"), r.URL.RawQuery)
		if err != nil {
			writeBillingError(w, r, err, logger)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		result, err := store.ReadProjectAllocationSummary(ctx, token, query)
		if err != nil {
			writeBillingError(w, r, err, logger)
			return
		}
		if err := contract.WriteResponse(w, r, http.StatusOK, result, nil); err != nil {
			logger.Warn("project allocation summary response write failed", plumelog.Fields{})
		}
	})
}

func ProjectAllocationSummaryQuery(tenant, project, raw string) (billing.ProjectAllocationQuery, error) {
	if len(raw) > 2048 {
		return billing.ProjectAllocationQuery{}, billing.ErrInvalid
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return billing.ProjectAllocationQuery{}, billing.ErrInvalid
	}
	q := billing.ProjectAllocationQuery{Tenant: tenant, Project: project, Limit: 50}
	for key, entries := range values {
		if len(entries) != 1 || entries[0] == "" {
			return billing.ProjectAllocationQuery{}, billing.ErrInvalid
		}
		value := entries[0]
		switch key {
		case "period":
			q.Period = value
		case "source":
			q.Source = value
		case "currency":
			q.Currency = value
		case "provider":
			q.Provider = value
		case "after_account":
			q.AfterAccount = value
		case "after_center":
			q.AfterCenter = value
		case "limit":
			q.Limit, err = strconv.Atoi(value)
			if err != nil || strconv.Itoa(q.Limit) != value {
				return billing.ProjectAllocationQuery{}, billing.ErrInvalid
			}
		default:
			return billing.ProjectAllocationQuery{}, billing.ErrInvalid
		}
	}
	if !q.Valid() {
		return billing.ProjectAllocationQuery{}, billing.ErrInvalid
	}
	return q, nil
}

func ProjectAllocationSummaryOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	coverage := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"eligible_accounts": openapi.Integer, "published_accounts": openapi.Integer, "currency_accounts": openapi.Integer,
		"allocated_accounts": openapi.Integer, "inconsistent_accounts": openapi.Integer, "complete": openapi.Boolean,
		"reported_billed_cost": openapi.String, "allocated_billed_cost": openapi.String,
	}}
	account := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"account": openapi.String, "provider": openapi.String, "billed_cost": openapi.String,
		"state":      openapi.String,
		"report":     {Type: "object", Properties: map[string]openapi.Schema{"revision": openapi.String, "sha256": openapi.String, "rows": openapi.Integer}},
		"allocation": {Type: "object", Properties: map[string]openapi.Schema{"revision": openapi.String, "policy_sha256": openapi.String}},
	}}
	center := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"center": openapi.String, "accounts": openapi.Integer, "billed_cost": openapi.String,
		"effective_cost": openapi.String, "list_cost": openapi.String,
	}}
	body := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"as_of": {Type: "string", Format: "date-time"}, "period": openapi.String, "source": openapi.String, "currency": openapi.String, "provider": openapi.String,
		"coverage": coverage, "accounts": {Type: "array", Items: &account}, "centers": {Type: "array", Items: &center},
		"next_account": openapi.String, "next_center": openapi.String,
	}}
	return openapi.Op{OperationID: "getProjectAllocationSummary", Summary: "Summarize current project billing allocations in the requested native currency",
		Security: readAuth,
		Params: []openapi.Param{
			{Name: "period", In: "query", Required: true, Schema: openapi.String, Description: "billing period YYYY-MM"},
			{Name: "source", In: "query", Required: true, Schema: openapi.String, Description: "native or focus-1.0"},
			{Name: "currency", In: "query", Required: true, Schema: openapi.String, Description: "three-letter uppercase native currency"},
			{Name: "provider", In: "query", Schema: openapi.String},
			{Name: "after_account", In: "query", Schema: openapi.String, Description: "take next_account from the previous page"},
			{Name: "after_center", In: "query", Schema: openapi.String, Description: "take next_center from the previous page"},
			{Name: "limit", In: "query", Schema: openapi.Integer, Description: "independent account and cost center page size, 1 to 100, default 50"},
		},
		Responses: map[string]openapi.Response{
			"200": {Description: "Coverage and partial or complete cost center totals with current report and allocation revisions",
				Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"data": body}}}}},
			"400": {Description: "invalid query parameters"}, "401": {Description: "missing or invalid authentication"},
			"403": {Description: "project billing administration required"}, "503": {Description: "billing storage unavailable"},
		}}
}
