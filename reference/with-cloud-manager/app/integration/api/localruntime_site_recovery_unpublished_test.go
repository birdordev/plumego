//go:build linux || darwin

package apitest

import (
	"errors"
	"os"
	"testing"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
)

func verifyUnpublishedSiteRecovery(t *testing.T, fixture siteRecoveryDrillFixture, profile delivery.SiteRecoveryDrillProfile,
	input localruntime.OperationInput, send func(string, string, string, string, int, any),
) {
	t.Helper()
	awaitLiveConnectorWorkflow(t, "database-only recovery receipt", func() bool {
		var op localruntime.Operation
		send("GET", editConnector+"/operations/"+input.ID, "viewer", "", 200, &op)
		return op.Status == "uncertain" && op.Receipt != nil && op.Receipt.State == "recovery_files_pending" && op.Receipt.Recovery == nil
	})
	var ledger struct {
		Items []struct {
			ID           string
			ReceiptState string `json:"receipt_state"`
			Measurement  *struct{}
		}
	}
	send("GET", "/v1/tenants/tenant/projects/project/recovery-operations?connector=site&kind=site-recovery-drill", "viewer", "", 200, &ledger)
	if len(ledger.Items) != 1 || ledger.Items[0].ID != input.ID ||
		ledger.Items[0].ReceiptState != "recovery_files_pending" || ledger.Items[0].Measurement != nil {
		t.Fatalf("ledger did not retain partial evidence: %+v", ledger)
	}
	if _, err := os.Lstat(profile.Destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("observation changed the destination: %v", err)
	}
	if report, err := delivery.VerifySiteRecoveryDrill(t.Context(), fixture.Profile, input.ID, input.Plan.SHA256); !errors.Is(err, delivery.ErrSiteRecoveryFilesPending) || report.Format != 0 {
		t.Fatalf("expected partial evidence with no final report: %+v %v", report, err)
	}
	if _, err := delivery.VerifySiteRecoveryDrill(t.Context(), fixture.Profile, input.ID+"-other", input.Plan.SHA256); err == nil || errors.Is(err, delivery.ErrSiteRecoveryFilesPending) {
		t.Fatalf("partial evidence was accepted for a different operation: %v", err)
	}
}
