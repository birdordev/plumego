package apitest

import (
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
)

func alterNativeProjectBackupReceipt(t *testing.T, db *sql.DB, tamper bool) {
	t.Helper()
	raw, err := os.ReadFile(os.Getenv("CMP_TEST_PROJECT_DATA_BACKUP_PROOF"))
	if err != nil {
		t.Fatal(err)
	}
	var proof delivery.ProjectDataBackupEvidence
	if err := json.Unmarshal(raw, &proof); err != nil {
		t.Fatal(err)
	}
	if tamper {
		proof.PayloadSHA256 = strings.Repeat("0", 64)
	}
	result, err := db.ExecContext(t.Context(), `UPDATE cmp_local_operations
		SET receipt=jsonb_set(receipt,'{project_data_backup,payload_sha256}',to_jsonb($1::text))
		WHERE operation_id='00000000-0000-4000-8000-000000000089'`, proof.PayloadSHA256)
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := result.RowsAffected(); rows != 1 || err != nil {
		t.Fatalf("expected one backup receipt: %d %v", rows, err)
	}
}

func observeProjectDataReclaim(t *testing.T, db *sql.DB, send func(string, string, string, any, int, any),
	id, op, claimURL, claimOperation string, plan localruntime.OperationPlan, work localruntime.OperationWork,
	targets map[string]json.RawMessage,
) map[string]string {
	t.Helper()
	if work.Operation.RunUntil == nil || time.Until(*work.Operation.RunUntil) < 100*time.Minute {
		t.Fatal("reclaim did not receive a long-running lease")
	}
	lease := map[string]string{"lease": work.Lease, "sha256": plan.SHA256}
	send("PUT", op+"/receipt", "agent", map[string]string{"lease": work.Lease, "sha256": plan.SHA256,
		"status": "succeeded", "state": "reclaimed"}, 409, nil)
	send("POST", claimURL, "agent", map[string]string{}, 200, nil)
	send("POST", op+"/renew", "agent", lease, 200, nil)
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_local_operations
		SET claim_until=clock_timestamp()-interval '1 second'
		WHERE operation_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	var resumed localruntime.OperationWork
	send("POST", claimOperation+"?mode=target", "agent", nil, 200, &resumed)
	if resumed.Mode != "observe" || resumed.Operation == nil || resumed.Operation.ID != id ||
		resumed.Operation.WriteAuthorizedAt == nil || resumed.Lease == "" || resumed.Lease == work.Lease {
		t.Fatalf("missing authorized observation lease: %+v", resumed.Operation)
	}
	send("PUT", op+"/receipt", "agent", map[string]string{"lease": work.Lease, "sha256": plan.SHA256,
		"status": "succeeded", "state": "data_reclaimed"}, 409, nil)
	send("POST", claimURL, "agent", targets, 200, nil)
	return map[string]string{"lease": resumed.Lease, "sha256": plan.SHA256}
}
