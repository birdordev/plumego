package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"with-cloud-manager/internal/operations"
)

const admissionTopic = "operation.admission.accepted"

type admissionDelivery struct {
	operations.RecoveryAdmission
	AdmissionID   string    `json:"admission_id"`
	DeliveryID    string    `json:"id"`
	Sequence      string    `json:"sequence"`
	Type          string    `json:"type"`
	SchemaVersion int       `json:"schema_version"`
	OccurredAt    time.Time `json:"occurred_at"`
	ResourceKind  string    `json:"resource_kind"`
}

func archivePITRAdmission(t *testing.T, db *sql.DB, target rolloutPowerTarget, w http.ResponseWriter, r *http.Request, body []byte) {
	t.Helper()
	var event admissionDelivery
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(&event)
	if err != nil || event.DeliveryID == "" || event.DeliveryID != r.Header.Get("X-Webhook-Delivery") ||
		event.Type != admissionTopic || event.SchemaVersion != 1 || event.Sequence == "" ||
		event.ID == "" || event.AdmissionID != "cmp-op-admission-v1:"+event.ID ||
		event.Tenant != "tenant" || event.Project != "project" || event.Account != target.provider || event.Region != target.region ||
		event.ResourceKind != "instance" || (event.Action != "start" && event.Action != "stop") ||
		event.AcceptedAt.IsZero() || event.OccurredAt.Before(event.AcceptedAt) ||
		event.ProviderRequestID != nil || event.Status != "queued" {
		t.Errorf("invalid admission archive payload: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	hash := sha256.Sum256(body)
	var id string
	err = db.QueryRowContext(r.Context(), `INSERT INTO fixture_admissions AS a (admission_id,delivery_id,body_hash,body)
		VALUES ($1,$2,$3,$4) ON CONFLICT (admission_id) DO UPDATE SET body_hash=EXCLUDED.body_hash
		WHERE (a.delivery_id,a.body_hash)=(EXCLUDED.delivery_id,EXCLUDED.body_hash)
		RETURNING admission_id`, event.AdmissionID, event.DeliveryID, hash[:], body).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		w.WriteHeader(http.StatusConflict)
		return
	}
	if err != nil {
		t.Errorf("record admission archive delivery: %v", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (r pitrEventReceiver) archivedAdmissions(t *testing.T, dispositions map[string]string) []operations.RecoveryAdmission {
	t.Helper()
	rows, err := r.db.QueryContext(t.Context(), "SELECT body FROM fixture_admissions ORDER BY admission_id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var admissions []operations.RecoveryAdmission
	for rows.Next() {
		var body []byte
		var event admissionDelivery
		if err := rows.Scan(&body); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(body, &event); err != nil {
			t.Fatal(err)
		}
		status, ok := dispositions[event.ID]
		if !ok {
			t.Fatalf("unexpected operation in independent archive: %s", event.ID)
		}
		event.Status = status
		admissions = append(admissions, event.RecoveryAdmission)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(admissions) != len(dispositions) {
		t.Fatalf("independent archive has %d admissions, want %d", len(admissions), len(dispositions))
	}
	return admissions
}
