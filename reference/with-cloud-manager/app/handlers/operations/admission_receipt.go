package operationhttp

import (
	"net/http"

	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/internal/operations"
)

const AdmissionReceiptPath = "by-idempotency-key"
const AdmissionReceiptRoute = ProjectOperationsRoute + "/" + AdmissionReceiptPath
const BatchAdmissionReceiptRoute = OperationBatchesRoute + "/" + AdmissionReceiptPath

func AdmissionReceiptHandler(store operations.Store, logger plumelog.StructuredLogger) http.Handler {
	return serveOperationRequestQuery(admissionReceiptKey, store.AdmissionReceipt, logger)
}

func BatchAdmissionReceiptHandler(store operations.Store, logger plumelog.StructuredLogger) http.Handler {
	return serveOperationRequestQuery(admissionReceiptKey, store.BatchAdmissionReceipt, logger)
}

func admissionReceiptKey(r *http.Request) (string, error) {
	keys := r.Header.Values("Idempotency-Key")
	if r.URL.RawQuery != "" || r.URL.ForceQuery || r.ContentLength != 0 || len(r.TransferEncoding) != 0 ||
		len(keys) != 1 || !operations.ValidOperationIdempotencyKey(keys[0]) {
		return "", operations.ErrInvalidQuery
	}
	return keys[0], nil
}

func AdmissionReceiptOpenAPI(auth []openapi.SecurityRequirement) openapi.Op {
	receipt := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "status": openapi.String, "created_at": {Type: "string", Format: "date-time"},
	}}
	return admissionReceiptOpenAPI("getProjectOperationAdmissionReceipt", "The caller's committed operation ID, current status, and creation time on the PostgreSQL primary.", receipt, auth)
}

func BatchAdmissionReceiptOpenAPI(auth []openapi.SecurityRequirement) openapi.Op {
	operation := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "account": openapi.String, "region": openapi.String, "asset_id": openapi.String,
		"action": openapi.String, "status": openapi.String, "resource_kind": openapi.String, "volume_id": openapi.String,
		"created_at": {Type: "string", Format: "date-time"},
	}}
	receipt := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "operations": {Type: "array", Items: &operation},
	}}
	return admissionReceiptOpenAPI("getProjectBatchAdmissionReceipt", "The caller's committed batch ID and all operations with current states in submission order on the PostgreSQL primary.", receipt, auth)
}

func admissionReceiptOpenAPI(operationID, description string, receipt openapi.Schema, auth []openapi.SecurityRequirement) openapi.Op {
	return openapi.Op{OperationID: operationID, Security: auth,
		Params: []openapi.Param{{Name: "Idempotency-Key", In: "header", Required: true, Schema: openapi.String,
			Description: "Exactly one original submission key, 1 to 128 characters matching [A-Za-z0-9][A-Za-z0-9_.:/-]*."}},
		Responses: map[string]openapi.Response{
			"200": {Description: description,
				Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
					Type: "object", Properties: map[string]openapi.Schema{"data": receipt},
				}}}},
			"400": {Description: "Missing, repeated, or invalid key, unexpected query string, or request body"},
			"401": {Description: "Credentials missing or invalid"},
			"403": {Description: "Project not accessible"},
			"404": {Description: "No receipt for this caller and key is visible in the primary read snapshot"},
			"503": {Description: "Operation ledger unavailable or connected to a PostgreSQL standby"},
		},
	}
}
