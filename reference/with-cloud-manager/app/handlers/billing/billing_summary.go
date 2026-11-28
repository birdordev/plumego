package billinghttp

import (
	"net/url"
	"strconv"

	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/internal/billing"
)

const BillingSummaryRoute = "/v1/tenants/:tenant/projects/:project/billing/summary"

func BillingSummaryQuery(tenant, project, raw string) (billing.ProjectSummaryQuery, error) {
	if len(raw) > 2048 {
		return billing.ProjectSummaryQuery{}, billing.ErrInvalid
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return billing.ProjectSummaryQuery{}, billing.ErrInvalid
	}
	q := billing.ProjectSummaryQuery{Tenant: tenant, Project: project, Limit: 50}
	for key, entries := range values {
		if len(entries) != 1 || entries[0] == "" {
			return billing.ProjectSummaryQuery{}, billing.ErrInvalid
		}
		value := entries[0]
		switch key {
		case "from":
			q.From = value
		case "through":
			q.Through = value
		case "source":
			q.Source = value
		case "currency":
			q.Currency = value
		case "provider":
			q.Provider = value
		case "after":
			q.After = value
		case "missing_only":
			if value != "true" && value != "false" {
				return billing.ProjectSummaryQuery{}, billing.ErrInvalid
			}
			q.MissingOnly = value == "true"
		case "limit":
			q.Limit, err = strconv.Atoi(value)
			if err != nil || strconv.Itoa(q.Limit) != value {
				return billing.ProjectSummaryQuery{}, billing.ErrInvalid
			}
		default:
			return billing.ProjectSummaryQuery{}, billing.ErrInvalid
		}
	}
	if !q.Valid() {
		return billing.ProjectSummaryQuery{}, billing.ErrInvalid
	}
	return q, nil
}

func BillingSummaryOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	month := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"period": openapi.String, "eligible_accounts": openapi.Integer, "published_accounts": openapi.Integer, "currency_accounts": openapi.Integer,
		"total": {Type: "object", Properties: map[string]openapi.Schema{
			"currency": openapi.String, "billed_cost": openapi.String, "effective_cost": openapi.String, "list_cost": openapi.String,
			"expected_billed_cost": openapi.String, "variance": openapi.String,
		}},
	}}
	account := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"period": openapi.String, "account": openapi.String, "provider": openapi.String, "billed_cost": openapi.String,
		"report": {Type: "object", Properties: map[string]openapi.Schema{
			"revision": openapi.String, "sha256": openapi.String, "rows": openapi.Integer,
		}},
	}}
	schema := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"data": {Type: "object", Properties: map[string]openapi.Schema{
			"from": openapi.String, "through": openapi.String, "source": openapi.String, "currency": openapi.String, "provider": openapi.String,
			"as_of": {Type: "string", Format: "date-time"}, "next": openapi.String,
			"months": {Type: "array", Items: &month}, "accounts": {Type: "array", Items: &account},
		}},
	}}
	return openapi.Op{
		OperationID: "getProjectBillingSummary",
		Summary:     "Aggregate the readable cloud accounts owned by the project in native currency, listing billing coverage and the latest revision included",
		Security:    readAuth,
		Params: []openapi.Param{
			{Name: "from", In: "query", Required: true, Schema: openapi.String, Description: "start period YYYY-MM"},
			{Name: "through", In: "query", Required: true, Schema: openapi.String, Description: "last period YYYY-MM, inclusive, at most 12 months"},
			{Name: "source", In: "query", Required: true, Schema: openapi.String, Description: "native or focus-1.0"},
			{Name: "currency", In: "query", Required: true, Schema: openapi.String, Description: "three-letter uppercase native currency; no conversion is performed"},
			{Name: "provider", In: "query", Schema: openapi.String, Description: "optional: tencent-cvm, alibaba-ecs, or huawei-ecs"},
			{Name: "missing_only", In: "query", Schema: openapi.Boolean, Description: "filter details to those not published for the selected source; monthly totals remain complete"},
			{Name: "limit", In: "query", Schema: openapi.Integer, Description: "detail page size 1 to 100, default 50"},
			{Name: "after", In: "query", Schema: openapi.String, Description: "keep the same filters and pass the next from the previous page"},
		},
		Responses: map[string]openapi.Response{
			"200": {Description: "Monthly costs, coverage, and paginated billing revisions under the same snapshot. Costs and source revisions are decimal strings.",
				Content: map[string]openapi.MediaType{"application/json": {Schema: schema}}},
			"400": {Description: "invalid query parameters or period range"},
			"401": {Description: "credentials missing, expired, or invalid"},
			"403": {Description: "current identity lacks project billing administration permission"},
			"503": {Description: "billing storage unavailable"},
		},
	}
}
