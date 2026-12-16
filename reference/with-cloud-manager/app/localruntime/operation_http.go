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

const operationRoute = connectorRoute + "/operations"
const operationItemRoute = operationRoute + "/:operation"
const operationClaimRoute = connectorRoute + "/operation-claim"
const localOperationBodyLimit = 4096
const localOperationPlanLimit = 16 << 10

func registerOperations(app *core.App, store Store) error {
	return errors.Join(
		app.Get(operationRoute, handler(store, app.Logger(), http.StatusOK, listOperations)),
		app.Post(operationRoute, handler(store, app.Logger(), http.StatusCreated, submitOperation)),
		app.Get(nativeReclaimsRoute, handler(store, app.Logger(), http.StatusOK, listNativeReclaimWork)),
		app.Put(nativeReclaimsRoute, handler(store, app.Logger(), http.StatusOK, reportNativeReclaims)),
		app.Post(nativeReclaimCancelRoute, handler(store, app.Logger(), http.StatusCreated, postNativeReclaimCancel)),
		app.Get(nativeReclaimStatusRoute, handler(store, app.Logger(), http.StatusOK, getNativeReclaimStatus)),
		app.Get(operationItemRoute, handler(store, app.Logger(), http.StatusOK, getOperation)),
		app.Put(operationItemRoute+"/review", handler(store, app.Logger(), http.StatusOK, reviewOperation)),
		app.Post(operationClaimRoute, handler(store, app.Logger(), http.StatusOK, claimOperation)),
		app.Post(operationItemRoute+"/authorize", handler(store, app.Logger(), http.StatusOK, authorizeOperation)),
		app.Post(operationItemRoute+"/renew", handler(store, app.Logger(), http.StatusOK, renewOperation)),
		app.Put(operationItemRoute+"/receipt", handler(store, app.Logger(), http.StatusOK, recordReceipt)),
	)
}

func submitOperation(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input OperationInput
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: localOperationPlanLimit}); err != nil {
		return nil, err
	}
	return store.SubmitOperation(ctx, req.token, req.scope, req.id, input)
}

func getOperation(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key := router.Param(r, "operation")
	if !validLabel.MatchString(key) || r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	return store.GetOperation(ctx, req.token, req.scope, req.id, key)
}

func reviewOperation(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key := router.Param(r, "operation")
	if !validLabel.MatchString(key) || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var review OperationReview
	if err := decodeOperation(r, &review); err != nil {
		return nil, err
	}
	return store.ReviewOperation(ctx, req.token, req.scope, req.id, key, review)
}

func claimOperation(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	switch r.URL.RawQuery {
	case "":
		return store.ClaimOperation(ctx, req.token, req.scope, req.id)
	case "mode=target":
		return store.claimTargetOperation(ctx, req.token, req.scope, req.id)
	default:
		return nil, ErrInvalid
	}
}

func authorizeOperation(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key := router.Param(r, "operation")
	if !validLabel.MatchString(key) || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input operationLeaseInput
	if err := decodeOperation(r, &input); err != nil {
		return nil, err
	}
	return store.authorizeOperationWrite(ctx, req.token, req.scope, req.id, key, input)
}

func renewOperation(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key := router.Param(r, "operation")
	if !validLabel.MatchString(key) || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input operationLeaseInput
	if err := decodeOperation(r, &input); err != nil {
		return nil, err
	}
	return store.renewOperation(ctx, req.token, req.scope, req.id, key, input)
}

type operationReceiptInput struct {
	OperationReceipt
	Lease string `json:"lease,omitempty"`
}

func recordReceipt(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key := router.Param(r, "operation")
	if !validLabel.MatchString(key) || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input operationReceiptInput
	if err := decodeOperation(r, &input); err != nil {
		return nil, err
	}
	return store.recordOperationReceipt(ctx, req.token, req.scope, req.id, key, input.Lease, input.OperationReceipt)
}

func decodeOperation(r *http.Request, dst any) error {
	return contract.DecodeUniqueJSONRequest(r, dst, contract.JSONRequestOptions{MaxBytes: localOperationBodyLimit})
}

func operationHints(hints map[string]openapi.Op, makeOp func(string, string, string, bool) openapi.Op) {
	for _, route := range []struct {
		key, id, status, description string
		write, agent                 bool
		body                         []string
	}{
		{"GET " + operationRoute, "listLocalOperations", "200", "List local operation plans and receipts", false, false, nil},
		{"POST " + operationRoute, "requestLocalOperation", "201", "Register an immutable local execution plan", true, false, []string{"id", "plan"}},
		{"GET " + nativeReclaimsRoute, "listNativeLNMPReclaimWork", "200", "List retired native LNMP operations awaiting reclamation observations", false, true, nil},
		{"PUT " + nativeReclaimsRoute, "reportNativeLNMPReclaims", "200", "Record approval-bound native LNMP reclamation observations", true, true, []string{"items"}},
		{"POST " + nativeReclaimCancelRoute, "requestNativeLNMPReclaimCancellation", "201", "Request cancellation of reclamation under a separate approval", true, false, []string{"id", "approval_sha256"}},
		{"GET " + nativeReclaimStatusRoute, "getNativeLNMPReclaimStatus", "200", "Read the reclamation status of an approved native LNMP retirement", false, false, nil},
		{"GET " + operationItemRoute, "getLocalOperation", "200", "Read a local operation and its receipt", false, false, nil},
		{"PUT " + operationItemRoute + "/review", "reviewLocalOperation", "200", "Approve or cancel a plan, or approve a verified continuation", true, false, []string{"sha256", "action"}},
		{"POST " + operationClaimRoute, "claimLocalOperation", "200", "Claim an approved operation or continuation, or reconcile it in observation mode", true, true, nil},
		{"POST " + operationItemRoute + "/authorize", "authorizeLocalOperationWrite", "200", "Recheck operation ownership, approval and recovery fence before native dispatch", true, true, []string{"sha256", "lease", "mode"}},
		{"POST " + operationItemRoute + "/renew", "renewLocalOperationLease", "200", "Renew an active local operation lease", true, true, []string{"sha256", "lease", "mode"}},
		{"PUT " + operationItemRoute + "/receipt", "recordLocalOperationReceipt", "200", "Record the observed outcome of a local operation, including verified recovery measurements", true, true, []string{"sha256", "status", "state", "lease", "recovery", "native_lnmp_database", "native_lnmp_provision", "native_lnmp_reclaim"}},
	} {
		op := makeOp(route.id, route.status, route.description, route.write)
		op.Responses["400"] = openapi.Response{Description: "Invalid local operation request"}
		op.Responses["404"] = openapi.Response{Description: "Unknown operation or connector"}
		if route.id == "claimLocalOperation" {
			op.Params = append(op.Params, openapi.Param{Name: "mode", In: "query", Schema: openapi.String})
		}
		if route.id == "listLocalOperations" || route.id == "listNativeLNMPReclaimWork" {
			op.Params = append(op.Params, openapi.Param{Name: "after", In: "query", Schema: openapi.String})
		}
		if route.agent {
			op.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
		}
		if len(route.body) > 0 {
			properties := make(map[string]openapi.Schema, len(route.body))
			for _, name := range route.body {
				properties[name] = openapi.String
			}
			if _, exists := properties["recovery"]; exists {
				properties["recovery"] = recoveryEvidenceSchema()
			}
			if _, exists := properties["native_lnmp_database"]; exists {
				database := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
					"format_version": {Type: "integer"}, "operation_id": openapi.String, "plan_sha256": openapi.String,
					"directory_sha256": openapi.String, "mysql_server_sha256": openapi.String,
				}}
				properties["native_lnmp_database"] = database
				properties["native_lnmp_provision"] = openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
					"database": database,
					"release": {Type: "object", Properties: map[string]openapi.Schema{
						"version": openapi.String, "artifact_sha256": openapi.String, "runtime_sha256": openapi.String,
						"nginx_revision": openapi.String, "observation_only": {Type: "boolean"},
					}},
				}}
			}
			if route.id == "reportNativeLNMPReclaims" || route.id == "recordLocalOperationReceipt" {
				item := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
					"site": openapi.String, "state": openapi.String,
					"approval_sha256": openapi.String, "recovery_point": openapi.String, "recovery_sha256": openapi.String,
					"tree_sha256": openapi.String, "not_before": {Type: "string", Format: "date-time"},
				}}
				if route.id == "reportNativeLNMPReclaims" {
					item.Properties["operation_id"] = openapi.String
					properties["items"] = openapi.Schema{Type: "array", Items: &item}
				} else {
					properties["native_lnmp_reclaim"] = item
				}
			}
			if _, exists := properties["plan"]; exists {
				properties["plan"] = openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
					"kind": openapi.String, "target": openapi.String, "resource": openapi.String, "action": openapi.String,
					"sha256": openapi.String, "version": openapi.String, "artifact_sha256": openapi.String, "baseline_sha256": openapi.String,
				}}
			}
			op.Body = &openapi.RequestBody{Required: true, Content: map[string]openapi.MediaType{
				"application/json": {Schema: openapi.Schema{Type: "object", Properties: properties}},
			}}
		}
		hints[route.key] = op
	}
}

func recoveryEvidenceSchema() openapi.Schema {
	properties := map[string]openapi.Schema{"objectives_met": {Type: "boolean"}}
	for _, name := range []string{"format_version", "observed_rpo_ms", "observed_rto_ms", "max_rpo_ms", "max_rto_ms"} {
		properties[name] = openapi.Schema{Type: "integer"}
	}
	for _, name := range []string{"recovery_point_at", "failure_at", "read_back_at"} {
		properties[name] = openapi.Schema{Type: "string", Format: "date-time"}
	}
	for _, name := range []string{"operation_id", "plan_sha256", "point_id", "point_sha256", "target", "target_version",
		"database_restore_sha256", "file_sample_sha256", "row_sample_sha256"} {
		properties[name] = openapi.String
	}
	return openapi.Schema{Type: "object", Properties: properties}
}
