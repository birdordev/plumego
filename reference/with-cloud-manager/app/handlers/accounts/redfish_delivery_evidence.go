package accounts

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/identity"
)

const RedfishDeliveryEvidencePath = "inventory-events/redfish/evidence"
const RedfishDeliveryEvidenceRoute = AccountsRoute + "/:account/" + RedfishDeliveryEvidencePath
const RedfishDeliveryEvidenceResponseLimit = 8 << 10

func RedfishDeliveryEvidenceHandler(store controller.Store, logger plumelog.StructuredLogger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, ok := transport.RequestCredential(r)
		if !ok || token == "" {
			transport.WriteAccountError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		if len(r.URL.RawQuery) > 1024 {
			transport.WriteAccountError(w, r, identity.ErrAccountInvalid, logger)
			return
		}
		query, err := url.ParseQuery(r.URL.RawQuery)
		site, principal, receipt := query["site"], query["principal"], query["receipt_id"]
		if err != nil || len(query) != 3 || len(site) != 1 || len(principal) != 1 || len(receipt) != 1 ||
			!models.ValidRequestSegment(site[0]) || !models.ValidRequestSegment(principal[0]) {
			transport.WriteAccountError(w, r, identity.ErrAccountInvalid, logger)
			return
		}
		target := controller.RedfishSubscriptionTarget{
			Scope:   identity.Scope{Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project")},
			Account: router.Param(r, "account"), Site: site[0],
		}
		evidence, err := store.RedfishEventDeliveryEvidenceByReceipt(r.Context(), target, token, principal[0], receipt[0])
		if err != nil {
			switch {
			case errors.Is(err, controller.ErrRedfishDeliveryMissing):
				err = contract.NewErrorBuilder().Type(contract.TypeNotFound).Message("Redfish delivery receipt was not found").Build()
			case errors.Is(err, controller.ErrRedfishDeliveryPending), errors.Is(err, identity.ErrAccountStale):
				err = contract.NewErrorBuilder().Type(contract.TypeConflict).Message("Redfish delivery evidence is not current").Build()
			}
			transport.WriteAccountError(w, r, err, logger)
			return
		}
		if err := contract.WriteResponse(w, r, http.StatusOK, evidence, nil); err != nil {
			logger.Warn("Redfish delivery evidence response write failed", plumelog.Fields{})
		}
	})
}

func redfishDeliveryEvidenceOpenAPI(operation func(string, string, string, bool) openapi.Op) openapi.Op {
	op := operation("getRedfishDeliveryEvidence", "200", "Verify a Redfish delivery and its qualifying scan against the primary database", false)
	op.Security = []openapi.SecurityRequirement{{"serviceBearer": {}}}
	op.Params = []openapi.Param{
		{Name: "site", In: "query", Required: true, Schema: openapi.String},
		{Name: "principal", In: "query", Required: true, Schema: openapi.String},
		{Name: "receipt_id", In: "query", Required: true, Schema: openapi.String, Description: "Hashed receipt ID returned by delivery verification."},
	}
	instant := openapi.Schema{Type: "string", Format: "date-time"}
	op.Responses["200"] = eventResponse(op.Responses["200"], openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"tenant": openapi.String, "project": openapi.String, "account": openapi.String, "site": openapi.String, "principal": openapi.String,
		"receipt_id": openapi.String, "delivery_sha256": openapi.String, "schedule_id": openapi.String,
		"credential_revision": openapi.String, "source_revision": openapi.String, "receipt_fence": openapi.String,
		"scan_fence": openapi.String, "scan_generation": openapi.String,
		"accepted_at": instant, "scan_started_at": instant, "scan_completed_at": instant,
	}})
	op.Responses["400"] = openapi.Response{Description: "Invalid scope or receipt query."}
	op.Responses["404"] = openapi.Response{Description: "No matching receipt in the approved scope."}
	op.Responses["409"] = openapi.Response{Description: "Evidence is stale, the plan is disabled or a qualifying scan is pending."}
	op.Responses["503"] = openapi.Response{Description: "Primary database evidence unavailable."}
	return op
}
