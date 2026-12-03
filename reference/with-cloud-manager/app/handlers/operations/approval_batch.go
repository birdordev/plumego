package operationhttp

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

const OperationApprovalBatchesPath = "operation-approval-batches"
const OperationApprovalBatchesRoute = "/v1/tenants/:tenant/projects/:project/" + OperationApprovalBatchesPath
const OperationApprovalBatchReceiptRoute = OperationApprovalBatchesRoute + "/" + AdmissionReceiptPath

func OperationApprovalBatchHandler(reviewer operations.BatchReviewer, logger plumelog.StructuredLogger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, authenticated := transport.RequestCredential(r)
		if !authenticated {
			transport.WriteAccountError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		keys := r.Header.Values("Idempotency-Key")
		if r.URL.RawQuery != "" || r.URL.ForceQuery || len(keys) != 1 || !operations.ValidOperationIdempotencyKey(keys[0]) {
			writeApprovalBatchError(w, r, operations.ErrInvalid, logger)
			return
		}
		var input operations.BatchApprovalInput
		if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: BatchBodyLimit}); err != nil {
			transport.WriteAccountError(w, r, err, logger)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		scope := identity.Scope{Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project")}
		receipt, err := reviewer.ReviewBatch(ctx, token, scope, keys[0], input)
		if err != nil {
			writeApprovalBatchError(w, r, err, logger)
			return
		}
		if err := contract.WriteResponse(w, r, http.StatusOK, receipt, nil); err != nil {
			logger.Warn("operation batch review response write failed", plumelog.Fields{})
		}
	})
}

func OperationApprovalBatchReceiptHandler(reviewer operations.BatchReviewer, logger plumelog.StructuredLogger) http.Handler {
	return serveOperationRequestQuery(admissionReceiptKey, reviewer.ReviewBatchReceipt, logger)
}

func writeApprovalBatchError(w http.ResponseWriter, r *http.Request, err error, logger plumelog.StructuredLogger) {
	if errors.Is(err, identity.ErrUnauthenticated) {
		transport.WriteAccountError(w, r, err, logger)
		return
	}
	kind, message, reason := contract.TypeUnavailable, "operation batch review is unavailable", ""
	switch {
	case errors.Is(err, operations.ErrInvalid):
		kind, message = contract.TypeBadRequest, "invalid operation batch review"
	case errors.Is(err, identity.ErrForbidden):
		kind, message = contract.TypeForbidden, "project or operation access is unavailable"
	case errors.Is(err, operations.ErrApprovalSnapshotStale), errors.Is(err, identity.ErrAccountStale), errors.Is(err, operations.ErrVolumeStale):
		kind, message = contract.TypePreconditionFailed, "current operation and resource versions required"
	case errors.Is(err, operations.ErrApprovalExpired):
		kind, message, reason = contract.TypeConflict, "operation approval deadline expired", "approval_expired"
	case errors.Is(err, operations.ErrTicketRequired):
		kind, message, reason = contract.TypeConflict, "current external change approval required", "change_ticket_required"
	case errors.Is(err, operations.ErrConflict):
		kind, message = contract.TypeConflict, "operation batch review conflicts with current state"
	}
	builder := contract.NewErrorBuilder().Type(kind).Message(message)
	if reason != "" {
		builder.Detail("reason", reason)
	}
	var item operations.BatchItemError
	if kind != contract.TypeUnavailable && errors.As(err, &item) {
		builder.Detail("index", item.Index)
	}
	transport.WriteAccountError(w, r, builder.Build(), logger)
}

func OperationApprovalBatchOpenAPI(hints map[string]openapi.Op, readAuth, writeAuth []openapi.SecurityRequirement) {
	receiptItem := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"id": openapi.String, "status": openapi.String}}
	receipt := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "decision": openapi.String, "items": {Type: "array", Items: &receiptItem},
	}}
	unavailable := openapi.Response{Description: "The operation approval store is unavailable or the configured standby could not verify the committed receipt. Retry with the original key."}
	read := admissionReceiptOpenAPI("getOperationApprovalBatchReceipt", "The requesting reviewer's immutable committed batch decision, verified on the durable standby when configured.", receipt, readAuth)
	read.Responses["503"] = unavailable
	hints["GET "+OperationApprovalBatchReceiptRoute] = read
	write := admissionReceiptOpenAPI("reviewOperationBatch", "Atomically recorded decision and resulting states in request order, verified on the durable standby when configured.", receipt, writeAuth)
	delete(write.Responses, "404")
	write.Responses["400"] = openapi.Response{Description: "Invalid key, body, or batch item"}
	write.Responses["409"] = openapi.Response{Description: "Conflicting key, expired approval, or current approval policy blocks an item"}
	write.Responses["412"] = openapi.Response{Description: "An operation or its resource has changed since review"}
	write.Responses["413"] = openapi.Response{Description: "Approval batch body exceeds the byte limit"}
	write.Responses["415"] = openapi.Response{Description: "Approval batch body requires a JSON media type"}
	write.Responses["503"] = unavailable
	item := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "observed_at": {Type: "string", Format: "date-time"},
	}}
	write.Body = &openapi.RequestBody{Required: true, Description: "Submit one approve or reject decision for up to 25 distinct pending instance operations. Use each item's updated_at when present, otherwise created_at.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"decision": openapi.String, "items": {Type: "array", Items: &item},
		}}}}}
	hints["POST "+OperationApprovalBatchesRoute] = write
}
