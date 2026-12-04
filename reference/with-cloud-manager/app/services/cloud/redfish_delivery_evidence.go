package cloud

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/identity"
)

const RedfishDeliveryEvidenceUsage = "verify-redfish-event-delivery TENANT PROJECT ACCOUNT SITE PRINCIPAL EVENT_ID"

type RedfishDeliveryReport struct {
	Version       int    `json:"version"`
	Verification  string `json:"verification"`
	BuildRevision string `json:"build_revision,omitempty"`
	controller.RedfishDeliveryEvidence
}

func ValidRedfishDeliveryEvidenceArgs(args []string) bool {
	if len(args) != 6 || args[5] == "" || len(args[5]) > 256 {
		return false
	}
	for _, arg := range args[:5] {
		if !models.ValidRequestSegment(arg) {
			return false
		}
	}
	return true
}

func RunRedfishDeliveryEvidence(ctx context.Context, db *sql.DB, args []string, token string, output io.Writer) error {
	if !ValidRedfishDeliveryEvidenceArgs(args) {
		return errors.New("usage: cloud-manager " + RedfishDeliveryEvidenceUsage)
	}
	target := controller.RedfishSubscriptionTarget{
		Scope: identity.Scope{Tenant: args[0], Project: args[1]}, Account: args[2], Site: args[3],
	}
	evidence, err := controller.NewStore(db).RedfishEventDeliveryEvidence(ctx, target, token, args[4], args[5])
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(RedfishDeliveryReport{
		Version: 1, Verification: "verified", BuildRevision: models.CurrentBuildRevision(), RedfishDeliveryEvidence: evidence,
	})
}
