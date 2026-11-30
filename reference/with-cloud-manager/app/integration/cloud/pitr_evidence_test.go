package cloudtest

import (
	"encoding/json"
	"testing"
	"time"
)

type pitrRecoveryEvidence struct {
	Provider                  string    `json:"provider"`
	Region                    string    `json:"region"`
	RestorePointAt            time.Time `json:"restore_point_at"`
	DisruptedAt               time.Time `json:"disrupted_at"`
	FencedAt                  time.Time `json:"source_fenced_at"`
	ReadyAt                   time.Time `json:"api_ready_at"`
	TakeoverAt                time.Time `json:"takeover_at"`
	SettledAt                 time.Time `json:"cloud_settled_at"`
	ReconciledAt              time.Time `json:"receipts_reconciled_at"`
	OriginalLeaseUntil        time.Time `json:"original_lease_until"`
	ConfirmedOperation        string    `json:"confirmed_operation"`
	RecoveredOperation        string    `json:"recovered_operation"`
	MissingPostPointAdmission string    `json:"missing_post_point_admission"`
	ProviderWrites            int32     `json:"provider_writes"`
	RecoveryPointLagMS        int64     `json:"recovery_point_lag_ms"`
	APIRecoveryMS             int64     `json:"api_recovery_ms"`
	CloudSettlementMS         int64     `json:"cloud_settlement_ms"`
	ReceiptReconciliationMS   int64     `json:"receipt_reconciliation_ms"`

	EventContinuity pitrEventContinuity `json:"event_continuity"`
}

type pitrEventContinuity struct {
	RetainedSequence  int64 `json:"retained_sequence,string"`
	DiscardedSequence int64 `json:"discarded_sequence,string"`
	RewoundSequence   int64 `json:"rewound_sequence,string"`
	RecoveredSequence int64 `json:"recovered_sequence,string"`
}

func logPITRRecovery(t *testing.T, evidence pitrRecoveryEvidence) {
	t.Helper()
	if evidence.RestorePointAt.After(evidence.DisruptedAt) || evidence.DisruptedAt.After(evidence.FencedAt) ||
		evidence.FencedAt.After(evidence.ReadyAt) || evidence.ReadyAt.After(evidence.TakeoverAt) ||
		evidence.TakeoverAt.After(evidence.SettledAt) || evidence.SettledAt.After(evidence.ReconciledAt) {
		t.Fatalf("non-monotonic PITR evidence: %+v", evidence)
	}
	evidence.RecoveryPointLagMS = evidence.DisruptedAt.Sub(evidence.RestorePointAt).Milliseconds()
	evidence.APIRecoveryMS = evidence.ReadyAt.Sub(evidence.DisruptedAt).Milliseconds()
	evidence.CloudSettlementMS = evidence.SettledAt.Sub(evidence.ReadyAt).Milliseconds()
	evidence.ReceiptReconciliationMS = evidence.ReconciledAt.Sub(evidence.SettledAt).Milliseconds()
	data, err := json.Marshal(evidence)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("physical_pitr=%s", data)
}
