package billinghttp

import (
	"context"
	"encoding/json"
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

const AllocationRoute = "/v1/tenants/:tenant/projects/:project/billing/allocations"

func AllocationHandler(store billing.Store, logger plumelog.StructuredLogger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, ok := transport.RequestCredential(r)
		if !ok {
			writeBillingError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		key, report, revision, err := AllocationQuery(router.Param(r, "tenant"), router.Param(r, "project"), r.URL.RawQuery)
		if err != nil {
			writeBillingError(w, r, err, logger)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		value, err := store.ReadAllocation(ctx, token, key, report, revision)
		if err != nil {
			writeBillingError(w, r, err, logger)
			return
		}
		w.Header().Set("ETag", strconv.Quote(value.Version))
		writeAllocationResponse(w, r, value, logger)
	})
}

func AllocationWriteHandler(store billing.Store, logger plumelog.StructuredLogger, preview bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, ok := transport.RequestCredential(r)
		if !ok {
			writeBillingError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		target, err := AllocationWriteQuery(router.Param(r, "tenant"), router.Param(r, "project"), r.URL.RawQuery, preview)
		if err != nil {
			writeBillingError(w, r, err, logger)
			return
		}
		expect, err := allocationMatch(r, preview)
		if err != nil {
			writeBillingError(w, r, err, logger)
			return
		}
		var raw json.RawMessage
		if err := contract.DecodeJSONRequest(r, &raw, contract.JSONRequestOptions{MaxBytes: billing.MaxAllocationPolicyBytes}); err != nil {
			writeBillingError(w, r, err, logger)
			return
		}
		policy, err := billingservice.DecodeAllocationPolicy(raw)
		if err != nil {
			writeBillingError(w, r, err, logger)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		var result any
		if preview {
			result, err = store.PreviewAllocation(ctx, token, target.key, target.revision, policy)
		} else {
			var published billing.Allocation
			published, err = store.PublishAllocation(ctx, token, target.key, target.revision, expect, target.reportDigest, target.policyDigest, policy)
			if err == nil {
				w.Header().Set("ETag", strconv.Quote(published.Version))
			}
			result = published
		}
		if err != nil {
			writeBillingError(w, r, err, logger)
			return
		}
		writeAllocationResponse(w, r, result, logger)
	})
}

func writeAllocationResponse(w http.ResponseWriter, r *http.Request, value any, logger plumelog.StructuredLogger) {
	if err := contract.WriteResponse(w, r, http.StatusOK, value, nil); err != nil {
		logger.Warn("billing allocation response write failed", plumelog.Fields{})
	}
}

func AllocationQuery(tenant, project, raw string) (billing.Key, int64, int64, error) {
	if len(raw) > 1024 {
		return billing.Key{}, 0, 0, billing.ErrInvalid
	}
	params, err := url.ParseQuery(raw)
	if err != nil {
		return billing.Key{}, 0, 0, billing.ErrInvalid
	}
	var revision int64
	if parts, exists := params["allocation_revision"]; exists {
		if len(parts) != 1 {
			return billing.Key{}, 0, 0, billing.ErrInvalid
		}
		parsed, ok := billingservice.ParseRevision(parts[0], false)
		if !ok {
			return billing.Key{}, 0, 0, billing.ErrInvalid
		}
		revision = parsed
		params.Del("allocation_revision")
	}
	key, report, err := BillingQuery(tenant, project, params.Encode())
	if err != nil || (report == 0 && revision > 0) {
		return billing.Key{}, 0, 0, billing.ErrInvalid
	}
	return key, report, revision, nil
}

func AllocationOpenAPI(auth []openapi.SecurityRequirement) openapi.Op {
	return openapi.Op{OperationID: "getBillingAllocation", Security: auth,
		Summary: "Read the native-currency cost allocation for a project account at a specific billing revision",
		Params: []openapi.Param{
			{Name: "account", In: "query", Required: true, Schema: openapi.String},
			{Name: "period", In: "query", Required: true, Schema: openapi.String, Description: "YYYY-MM"},
			{Name: "source", In: "query", Required: true, Schema: openapi.String},
			{Name: "revision", In: "query", Schema: openapi.Integer, Description: "billing revision; defaults to the current report"},
			{Name: "allocation_revision", In: "query", Schema: openapi.Integer, Description: "allocation revision. When explicitly specified, the billing revision is required"},
		}, Responses: map[string]openapi.Response{
			"200": {Description: "Rule digest, billing revision, and amounts reconciled by cost center and native currency"},
			"400": {Description: "invalid query parameters or revisions"},
			"401": {Description: "credentials missing, expired, or invalid"},
			"403": {Description: "administrator permission on the account's owning project required"},
			"404": {Description: "the corresponding billing or allocation revision does not exist"},
			"503": {Description: "allocation storage unavailable"},
		}}
}
