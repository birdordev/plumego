package apitest

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
)

type nativeProjectRestoreFixture struct {
	Plan  localruntime.OperationPlan          `json:"plan"`
	Proof delivery.ProjectDataRestoreEvidence `json:"proof"`
}

func readNativeProjectRestore(t *testing.T, path string) nativeProjectRestoreFixture {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var site nativeProjectRestoreFixture
	if err := json.Unmarshal(raw, &site); err != nil {
		t.Fatal(err)
	}
	if site.Proof.OperationID == "" || site.Plan.Action != delivery.ProjectDataRestore || site.Proof.PlanSHA != site.Plan.SHA256 {
		t.Fatal("inconsistent site restore fixture")
	}
	return site
}

func settleNativeProjectRestore(t *testing.T, send func(string, string, string, any, int, any),
	op string, work localruntime.OperationWork, plan localruntime.OperationPlan,
) localruntime.Operation {
	t.Helper()
	if work.Operation.RunUntil == nil || time.Until(*work.Operation.RunUntil) < 100*time.Minute {
		t.Fatal("isolated restore did not receive a renewable lease")
	}
	lease := map[string]string{"lease": work.Lease, "sha256": plan.SHA256}
	send("POST", op+"/renew", "agent", lease, 200, nil)
	send("POST", op+"/authorize", "agent", lease, 200, nil)
	site := readNativeProjectRestore(t, os.Getenv("CMP_TEST_PROJECT_DATA_RESTORE_FIXTURE"))
	proof := site.Proof
	// 保留真实恢复证据和耗时，使用本次隔离数据库的派发时钟。
	proof.ReadBackAt = time.Now().UTC()
	proof.StartedAt = proof.ReadBackAt.Add(-time.Duration(proof.ObservedRTOMS) * time.Millisecond)
	receipt := map[string]any{"lease": work.Lease, "sha256": plan.SHA256, "status": "succeeded", "state": "data_restored"}
	send("PUT", op+"/receipt", "agent", receipt, 409, nil)
	wrong := proof
	wrong.ObservedRPOMS++
	receipt["project_data_restore"] = wrong
	send("PUT", op+"/receipt", "agent", receipt, 409, nil)
	receipt["project_data_restore"] = proof
	var finished localruntime.Operation
	send("PUT", op+"/receipt", "agent", receipt, 200, &finished)
	send("PUT", op+"/receipt", "agent", receipt, 200, nil)
	var ledger recoveryLedgerTestPage
	send("GET", recoveryLedgerPath+"?kind=site-project-data-restore", "admin", nil, 200, &ledger)
	if len(ledger.Items) != 1 || ledger.Items[0].ID != finished.ID || ledger.Items[0].Kind != "site-project-data-restore" ||
		ledger.Items[0].Budget != nil || ledger.Items[0].Measurement == nil ||
		ledger.Items[0].Measurement.RPOMS != proof.ObservedRPOMS || ledger.Items[0].Measurement.RTOMS != proof.ObservedRTOMS {
		t.Fatalf("isolated restore measurements are missing from the recovery ledger: %+v", ledger)
	}
	return finished
}
