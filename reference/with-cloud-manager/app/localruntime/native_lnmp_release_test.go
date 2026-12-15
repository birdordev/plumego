package localruntime

import (
	"encoding/json"
	"strings"
	"testing"

	"with-cloud-manager/app/delivery"
)

func TestNativeLNMPReadinessEvidencePolicy(t *testing.T) {
	digest := strings.Repeat("a", 64)
	for _, check := range []struct {
		name, mode, state, status string
		required, accepted        bool
	}{
		{"legacy completion without explicit readiness proof", "restart", "active", operationSucceeded, false, true},
		{"new completion without readiness proof", "restart", "active", operationSucceeded, true, false},
		{"new rollback without proof of the previous release", "restart", "rolled_back", operationRejected, true, false},
		{"new failed install with no previous release", "install", "rolled_back", operationRejected, true, true},
	} {
		t.Run(check.name, func(t *testing.T) {
			p := OperationPlan{Kind: nativeLNMPReleaseKind, Action: "deploy", Version: "v2"}
			manifest := delivery.NativeLNMPApprovalPlan{
				HostSHA256: digest, CandidateSHA: digest, Mode: check.mode, RequireReadinessEvidence: check.required,
			}
			if check.mode != "install" {
				manifest.CurrentSHA, manifest.CurrentVersion = digest, "v1"
			}
			body, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			p.Manifest = string(body)
			if got := p.acceptsNativeLNMPReleaseEvidence(OperationReceipt{Status: check.status, State: check.state}); got != check.accepted {
				t.Errorf("accepted readiness evidence policy = %t, want %t", got, check.accepted)
			}
		})
	}
}
