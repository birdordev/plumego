package cloudtest

import (
	"database/sql"
	"testing"

	"with-cloud-manager/internal/operations"
)

func assertRedfishObservationDelay(t *testing.T, db *sql.DB, op operations.Operation) {
	t.Helper()
	if op.OutcomeReason != "provider_accepted" || op.ProviderRequestID != "" {
		t.Fatalf("unexpected asynchronous receipt: %+v", op)
	}
	var status string
	var attempts int
	var notDue bool
	err := db.QueryRowContext(t.Context(), `SELECT status,attempts,
		available_at >= updated_at+interval '110 seconds' AND available_at>clock_timestamp()
		FROM cmp_operation_tasks WHERE id=$1`, op.ID).Scan(&status, &attempts, &notDue)
	if err != nil || status != "queued" || attempts != 0 || !notDue {
		t.Fatalf("incorrect persisted observation delay: status=%q attempts=%d notDue=%t err=%v", status, attempts, notDue, err)
	}
}
