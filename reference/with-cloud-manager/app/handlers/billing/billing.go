package billinghttp

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
	billingservice "with-cloud-manager/app/services/billing"
	"with-cloud-manager/internal/billing"
	"with-cloud-manager/internal/identity"
)

const BillingRoute = "/v1/tenants/:tenant/projects/:project/billing/reports"

func BillingHandler(store billing.Store, logger plumelog.StructuredLogger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, authenticated := transport.RequestCredential(r)
		if !authenticated {
			transport.WriteAccountError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		key, revision, err := BillingQuery(router.Param(r, "tenant"), router.Param(r, "project"), r.URL.RawQuery)
		if err != nil {
			writeBillingError(w, r, err, logger)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		report, err := store.Get(ctx, token, key, revision)
		if err != nil {
			writeBillingError(w, r, err, logger)
			return
		}
		revisionText := strconv.FormatInt(report.Revision, 10)
		w.Header().Set("ETag", strconv.Quote(revisionText))
		if err := contract.WriteResponse(w, r, http.StatusOK, struct {
			billing.Report
			RevisionText string `json:"revision_text"`
		}{Report: report, RevisionText: revisionText}, nil); err != nil {
			logger.Warn("billing report response write failed", plumelog.Fields{})
		}
	})
}

func BillingSummaryHandler(store billing.Store, logger plumelog.StructuredLogger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, authenticated := transport.RequestCredential(r)
		if !authenticated {
			transport.WriteAccountError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		query, err := BillingSummaryQuery(router.Param(r, "tenant"), router.Param(r, "project"), r.URL.RawQuery)
		if err != nil {
			writeBillingError(w, r, err, logger)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		summary, err := store.ReadProjectSummary(ctx, token, query)
		if err != nil {
			writeBillingError(w, r, err, logger)
			return
		}
		if err := contract.WriteResponse(w, r, http.StatusOK, summary, nil); err != nil {
			logger.Warn("billing summary response write failed", plumelog.Fields{})
		}
	})
}

func BillingQuery(tenant, project, raw string) (billing.Key, int64, error) {
	if len(raw) > 1024 {
		return billing.Key{}, 0, billing.ErrInvalid
	}
	query, err := url.ParseQuery(raw)
	if err != nil {
		return billing.Key{}, 0, billing.ErrInvalid
	}
	var revision int64
	for key, values := range query {
		if len(values) != 1 || values[0] == "" {
			return billing.Key{}, 0, billing.ErrInvalid
		}
		switch key {
		case "account", "period", "source":
		case "revision":
			var ok bool
			revision, ok = billingservice.ParseRevision(values[0], false)
			if !ok {
				return billing.Key{}, 0, billing.ErrInvalid
			}
		default:
			return billing.Key{}, 0, billing.ErrInvalid
		}
	}
	key := billing.Key{Tenant: tenant, Project: project, Account: query.Get("account"), Period: query.Get("period"), Source: query.Get("source")}
	if !key.Valid() {
		return billing.Key{}, 0, billing.ErrInvalid
	}
	return key, revision, nil
}

func writeBillingError(w http.ResponseWriter, r *http.Request, err error, logger plumelog.StructuredLogger) {
	if _, ok := contract.AsAPIError(err); ok {
		transport.WriteAccountError(w, r, err, logger)
		return
	}
	switch {
	case errors.Is(err, billing.ErrInvalid):
		err = contract.NewErrorBuilder().Type(contract.TypeBadRequest).Message("invalid billing query or configuration").Build()
	case errors.Is(err, billing.ErrNotFound):
		err = contract.NewErrorBuilder().Type(contract.TypeNotFound).Message("billing record not found").Build()
	case errors.Is(err, billing.ErrBudgetExists):
		err = contract.NewErrorBuilder().Type(contract.TypeConflict).Message("billing budget already exists").Build()
	case errors.Is(err, billing.ErrAllocationConflict):
		err = contract.NewErrorBuilder().Type(contract.TypePreconditionFailed).Message("current allocation revision and matching preview required").Build()
	case errors.Is(err, billing.ErrBudgetStale):
		err = contract.NewErrorBuilder().Type(contract.TypePreconditionFailed).Message("current budget ETag required").Build()
	case errors.Is(err, identity.ErrUnauthenticated), errors.Is(err, identity.ErrForbidden):
	default:
		err = contract.NewErrorBuilder().Type(contract.TypeUnavailable).Message("billing report is unavailable").Build()
	}
	transport.WriteAccountError(w, r, err, logger)
}

func BillingOpenAPI(readAuth []openapi.SecurityRequirement) openapi.Op {
	return openapi.Op{
		OperationID: "getBillingReport",
		Summary:     "Read the billing revision for the owning project with native-currency costs and reconciliation variances",
		Security:    readAuth,
		Params: []openapi.Param{
			{Name: "account", In: "query", Required: true, Schema: openapi.String},
			{Name: "period", In: "query", Required: true, Schema: openapi.String, Description: "YYYY-MM"},
			{Name: "source", In: "query", Required: true, Schema: openapi.String, Description: "native or focus-1.0"},
			{Name: "revision", In: "query", Schema: openapi.Integer, Description: "specific historical revision; omit to read the current revision"},
		},
		Responses: map[string]openapi.Response{
			"200": {Description: "Current or historical billing summary, decimal-string costs, original file digest, and reconciliation variances. revision_text is the exact revision string matching the ETag."},
			"400": {Description: "invalid query parameters"},
			"401": {Description: "credentials missing, expired, or invalid"},
			"403": {Description: "current identity lacks account administration permission on the owning project"},
			"404": {Description: "the billing report or specified revision does not exist"},
			"503": {Description: "billing storage unavailable"},
		},
	}
}
