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

const BudgetRoute = "/v1/tenants/:tenant/projects/:project/billing/budget"
const ProjectBudgetRoute = "/v1/tenants/:tenant/projects/:project/billing/project-budget"

func BudgetHandler(store billing.Store, logger plumelog.StructuredLogger) http.Handler {
	return billingBudgetEndpoint(BudgetQuery, store.GetBudget, store.SaveBudget,
		func(budget billing.Budget) string { return strconv.FormatInt(budget.Revision, 10) }, 1024, logger)
}

func ProjectBudgetHandler(store billing.Store, logger plumelog.StructuredLogger) http.Handler {
	return billingBudgetEndpoint(ProjectBudgetQuery, store.GetProjectBudget, store.SaveProjectBudget,
		func(budget billing.ProjectBudget) string { return budget.Revision }, 16<<10, logger)
}

func billingBudgetEndpoint[Key, Input, Budget any](
	parse func(string, string, string) (Key, error),
	read func(context.Context, string, Key) (Budget, error),
	save func(context.Context, string, Key, int64, Input) (Budget, error),
	version func(Budget) string, maxBody int64, logger plumelog.StructuredLogger,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, ok := transport.RequestCredential(r)
		if !ok {
			writeBillingError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		key, err := parse(router.Param(r, "tenant"), router.Param(r, "project"), r.URL.RawQuery)
		if err != nil {
			writeBillingError(w, r, err, logger)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		var budget Budget
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			revision, input, inputErr := billingBudgetInput[Input](r, maxBody)
			if inputErr != nil {
				writeBillingError(w, r, inputErr, logger)
				return
			}
			budget, err = save(ctx, token, key, revision, input)
		} else {
			budget, err = read(ctx, token, key)
		}
		if err != nil {
			writeBillingError(w, r, err, logger)
			return
		}
		w.Header().Set("ETag", strconv.Quote(version(budget)))
		if r.Method == http.MethodPost {
			err = contract.WriteResponse(w, r, http.StatusCreated, budget, nil)
		} else {
			err = contract.WriteResponse(w, r, http.StatusOK, budget, nil)
		}
		if err != nil {
			logger.Warn("billing budget response write failed", plumelog.Fields{})
		}
	})
}

func billingBudgetInput[Input any](r *http.Request, maxBody int64) (int64, Input, error) {
	var revision int64
	var input Input
	if r.Method == http.MethodPut {
		var ok bool
		revision, ok = transport.AccountRevision(r)
		if !ok {
			return 0, input, billing.ErrBudgetStale
		}
	} else if len(r.Header.Values("If-Match")) != 0 {
		return 0, input, billing.ErrInvalid
	}
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: maxBody}); err != nil {
		return 0, input, err
	}
	return revision, input, nil
}

func BudgetQuery(tenant, project, raw string) (billing.BudgetKey, error) {
	if len(raw) > 1024 {
		return billing.BudgetKey{}, billing.ErrInvalid
	}
	query, err := url.ParseQuery(raw)
	if err != nil || len(query["currency"]) != 1 || len(query["basis"]) != 1 || query.Has("revision") {
		return billing.BudgetKey{}, billing.ErrInvalid
	}
	key := billing.BudgetKey{Currency: query.Get("currency"), Basis: query.Get("basis")}
	query.Del("currency")
	query.Del("basis")
	key.Key, _, err = BillingQuery(tenant, project, query.Encode())
	if err != nil || !key.Valid() {
		return billing.BudgetKey{}, billing.ErrInvalid
	}
	return key, nil
}

func ProjectBudgetQuery(tenant, project, raw string) (billing.ProjectBudgetKey, error) {
	if len(raw) > 1024 {
		return billing.ProjectBudgetKey{}, billing.ErrInvalid
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return billing.ProjectBudgetKey{}, billing.ErrInvalid
	}
	for _, name := range []string{"period", "source", "currency", "basis"} {
		if len(values[name]) != 1 {
			return billing.ProjectBudgetKey{}, billing.ErrInvalid
		}
	}
	key := billing.ProjectBudgetKey{Tenant: tenant, Project: project, Period: values.Get("period"),
		Source: values.Get("source"), Currency: values.Get("currency"), Basis: values.Get("basis")}
	values.Del("period")
	values.Del("source")
	values.Del("currency")
	values.Del("basis")
	if len(values) > 0 {
		if len(values) != 1 || len(values["center"]) != 1 || values.Get("center") == "" {
			return billing.ProjectBudgetKey{}, billing.ErrInvalid
		}
		key.Center = values.Get("center")
	}
	if !key.Valid() {
		return billing.ProjectBudgetKey{}, billing.ErrInvalid
	}
	return key, nil
}

func BudgetOpenAPI(hints map[string]openapi.Op, readAuth, writeAuth []openapi.SecurityRequirement) {
	scope := []openapi.Param{
		{Name: "period", In: "query", Required: true, Schema: openapi.String, Description: "YYYY-MM"},
		{Name: "source", In: "query", Required: true, Schema: openapi.String, Description: "native or focus-1.0"},
		{Name: "currency", In: "query", Required: true, Schema: openapi.String},
		{Name: "basis", In: "query", Required: true, Schema: openapi.String, Description: "billed or effective"},
	}
	addBudgetOpenAPI(hints, BudgetRoute, "BillingBudget", "Current budget, status, cost basis, and the billing revision used. Amounts are decimal strings",
		append([]openapi.Param{{Name: "account", In: "query", Required: true, Schema: openapi.String}}, scope...),
		readAuth, writeAuth, false)
	addBudgetOpenAPI(hints, ProjectBudgetRoute, "ProjectBillingBudget", "Project or cost center budget with selected-account coverage. Amounts and source revisions are decimal strings.",
		append(scope, openapi.Param{Name: "center", In: "query", Schema: openapi.String, Description: "Optional allocation center. Omit for the project-wide budget."}),
		readAuth, writeAuth, true)
}

func addBudgetOpenAPI(hints map[string]openapi.Op, route, suffix, description string, params []openapi.Param,
	readAuth, writeAuth []openapi.SecurityRequirement, project bool,
) {
	responses := func(status string) map[string]openapi.Response {
		return map[string]openapi.Response{
			status: {Description: description},
			"400":  {Description: "invalid query or budget configuration"},
			"401":  {Description: "credentials missing, expired, or invalid"},
			"403":  {Description: "administrator permission on the owning project required"},
			"503":  {Description: "budget storage unavailable"},
		}
	}
	read := openapi.Op{OperationID: "get" + suffix, Params: params, Security: readAuth, Responses: responses("200")}
	read.Responses["404"] = openapi.Response{Description: "budget not yet configured"}
	create := openapi.Op{OperationID: "create" + suffix, Params: params, Security: writeAuth, Responses: responses("201")}
	create.Responses["409"] = openapi.Response{Description: "budget already exists"}
	update := openapi.Op{OperationID: "update" + suffix, Params: append(append([]openapi.Param(nil), params...),
		openapi.Param{Name: "If-Match", In: "header", Required: true, Schema: openapi.String}),
		Security: writeAuth, Responses: responses("200")}
	update.Responses["412"] = openapi.Response{Description: "current budget ETag required"}
	fields := map[string]openapi.Schema{"limit": openapi.String, "warning_percent": openapi.Integer, "enabled": {Type: "boolean"}}
	bodyDescription := "Limit is a positive decimal string, warning percentage is 1 to 99, and enabled state is required."
	if project {
		fields["accounts"] = openapi.Schema{Type: "array", Items: &openapi.String}
		bodyDescription += "accounts must list 1 to 100 distinct cloud accounts; submit the complete range when updating."
		content := map[string]openapi.MediaType{"application/json": {Schema: projectBudgetResponseSchema()}}
		read.Responses["200"] = openapi.Response{Description: description, Content: content}
		create.Responses["201"] = openapi.Response{Description: description, Content: content}
		update.Responses["200"] = openapi.Response{Description: description, Content: content}
	}
	body := &openapi.RequestBody{Required: true, Description: bodyDescription,
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object",
			Properties: fields,
		}}}}
	create.Body, update.Body = body, body
	for _, problems := range []map[string]openapi.Response{create.Responses, update.Responses} {
		problems["413"] = openapi.Response{Description: "body exceeds the size limit"}
		problems["415"] = openapi.Response{Description: "invalid media type"}
	}
	hints["GET "+route], hints["POST "+route], hints["PUT "+route] = read, create, update
}

func projectBudgetResponseSchema() openapi.Schema {
	account := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"account": openapi.String, "state": openapi.String, "report_revision": openapi.String, "allocation_revision": openapi.String, "amount": openapi.String,
	}}
	return openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"data": {Type: "object", Properties: map[string]openapi.Schema{
			"id": {Type: "string", Format: "uuid"}, "period": openapi.String, "source": openapi.String,
			"currency": openapi.String, "basis": openapi.String, "center": openapi.String, "limit": openapi.String, "warning_percent": openapi.Integer,
			"enabled": openapi.Boolean, "revision": openapi.String, "updated_at": {Type: "string", Format: "date-time"},
			"state": openapi.String, "spent": openapi.String, "observed_accounts": openapi.Integer,
			"accounts": {Type: "array", Items: &account},
		}},
	}}
}
