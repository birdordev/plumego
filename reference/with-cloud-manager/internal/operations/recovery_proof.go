package operations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode"

	"with-cloud-manager/internal/provider"
)

const RecoveryProofMigration = "0212_operation_recovery_proofs"

const RecoveryProofResourceKindVersion = 2
const RecoveryProofVersion = 3
const RecoveryProofReconciliationVersion = 4
const MaxRecoveryProofOperations = 50000

var ErrRecoveryAdmissionMissing = errors.New("recovery proof contains an admission missing from the restored ledger")
var ErrRecoveryAdmissionMismatch = errors.New("recovery proof conflicts with a restored admission or terminal outcome")
var ErrRecoveryAdmissionUncovered = errors.New("restored ledger contains an admission missing from the recovery proof")

type RecoveryProof struct {
	Version                       int                 `json:"version"`
	Generation                    int64               `json:"generation"`
	FreezeEvidence                string              `json:"freeze_evidence_ref"`
	Evidence                      string              `json:"evidence_ref"`
	CutoffAt                      time.Time           `json:"cutoff_at"`
	CoverageFrom                  time.Time           `json:"coverage_from"`
	ExpectedOperations            []RecoveryAdmission `json:"expected_operations"`
	RequireArchiveResourceBinding bool                `json:"require_archive_resource_binding,omitempty"`
	ClientReportSHA256            []string            `json:"client_report_sha256,omitempty"`
	AdmissionReconciliationSHA256 []string            `json:"admission_reconciliation_sha256,omitempty"`
}

type RecoveryAdmission struct {
	ID                string    `json:"operation_id"`
	Tenant            string    `json:"tenant"`
	Project           string    `json:"project"`
	Account           string    `json:"account"`
	Region            string    `json:"region"`
	ResourceKind      string    `json:"resource_kind,omitempty"`
	Action            string    `json:"action"`
	AcceptedAt        time.Time `json:"accepted_at"`
	Status            string    `json:"status"`
	ProviderRequestID *string   `json:"provider_request_id,omitempty"`
	AssetID           *string   `json:"asset_id,omitempty"`
	VolumeID          *string   `json:"volume_id,omitempty"`
}

func (p RecoveryProof) Validate() error {
	if p.Version < 1 || p.Version > RecoveryProofReconciliationVersion || (p.RequireArchiveResourceBinding && p.Version < RecoveryProofVersion) ||
		p.Generation <= 0 || !evidenceReference.MatchString(p.FreezeEvidence) ||
		!evidenceReference.MatchString(p.Evidence) || p.FreezeEvidence == p.Evidence ||
		p.CoverageFrom.IsZero() || !p.CoverageFrom.Before(p.CutoffAt) ||
		!p.CoverageFrom.Equal(p.CoverageFrom.Truncate(time.Microsecond)) || !p.CutoffAt.Equal(p.CutoffAt.Truncate(time.Microsecond)) ||
		p.ExpectedOperations == nil || len(p.ExpectedOperations) > MaxRecoveryProofOperations || !p.validReportDigests() {
		return ErrInvalid
	}
	seen := make(map[string]bool, len(p.ExpectedOperations))
	for _, item := range p.ExpectedOperations {
		if !operationKey.MatchString(item.ID) || seen[item.ID] || !operationKey.MatchString(item.Tenant) ||
			!operationKey.MatchString(item.Project) || !operationKey.MatchString(item.Account) ||
			(item.Region != "" && !operationKey.MatchString(item.Region)) || !operationKey.MatchString(item.Action) ||
			(p.Version == 1 && item.ResourceKind != "") ||
			(p.Version >= RecoveryProofResourceKindVersion && !operationKey.MatchString(item.ResourceKind)) ||
			!item.validRecoveryTargets(p.Version, p.RequireArchiveResourceBinding) ||
			item.AcceptedAt.IsZero() || item.AcceptedAt.After(p.CutoffAt) || !item.AcceptedAt.Equal(item.AcceptedAt.Truncate(time.Microsecond)) ||
			(item.Status != "succeeded" && item.Status != "failed") ||
			(item.ProviderRequestID != nil && *item.ProviderRequestID != "" && !requestIDPattern.MatchString(*item.ProviderRequestID)) {
			return ErrInvalid
		}
		seen[item.ID] = true
	}
	return nil
}

func (p RecoveryProof) validReportDigests() bool {
	if p.Version < RecoveryProofVersion && len(p.ClientReportSHA256) != 0 ||
		(p.Version == RecoveryProofReconciliationVersion) != (len(p.AdmissionReconciliationSHA256) != 0) ||
		len(p.ClientReportSHA256)+len(p.AdmissionReconciliationSHA256) > len(p.ExpectedOperations) {
		return false
	}
	return sortedRecoveryDigests(p.ClientReportSHA256) && sortedRecoveryDigests(p.AdmissionReconciliationSHA256)
}

func sortedRecoveryDigests(digests []string) bool {
	for i, digest := range digests {
		if len(digest) != sha256.Size*2 || digest != strings.ToLower(digest) || (i > 0 && digests[i-1] >= digest) {
			return false
		}
		if _, err := hex.DecodeString(digest); err != nil {
			return false
		}
	}
	return true
}

func (a RecoveryAdmission) validRecoveryTargets(version int, required bool) bool {
	if a.AssetID == nil && a.VolumeID == nil {
		return !required
	}
	if version < RecoveryProofVersion || a.AssetID == nil || a.VolumeID == nil ||
		!validRecoveryTargetID(*a.AssetID) || !validRecoveryTargetID(*a.VolumeID) {
		return false
	}
	return !volumeAction(a.Action) || *a.AssetID != "" && *a.VolumeID != ""
}

func validRecoveryTargetID(value string) bool {
	return len(value) <= provider.MaxObjectIDSize && !strings.ContainsFunc(value, unicode.IsControl)
}

func (p RecoveryProof) matchesFence(fence RecoveryFence) bool {
	return fence.Generation == p.Generation && fence.FreezeEvidence == p.FreezeEvidence &&
		fence.CutoffAt != nil && fence.CutoffAt.Equal(p.CutoffAt)
}

func recoveryProofInput(proof RecoveryProof, digest [sha256.Size]byte) (string, error) {
	if digest == ([sha256.Size]byte{}) || proof.Validate() != nil {
		return "", ErrInvalid
	}
	expected, err := json.Marshal(proof.ExpectedOperations)
	if err != nil {
		return "", ErrInvalid
	}
	return string(expected), nil
}

const recoveryAdmissionComparisonSQL = `WITH expected AS MATERIALIZED (
		SELECT * FROM jsonb_to_recordset($1::jsonb) AS expected(operation_id text,tenant text,project text,
			account text,region text,resource_kind text,action text,accepted_at timestamptz,status text,provider_request_id text,
			asset_id text,volume_id text)
	), compared AS MATERIALIZED (
		SELECT e.operation_id,e.tenant,e.project,e.account,e.region,e.action,e.status AS expected_status,
			CASE WHEN scope.matches THEN o.status ELSE '' END AS restored_status,
			CASE WHEN scope.matches THEN COALESCE(o.provider_request_id,'')<>'' ELSE false END AS receipt_recorded,
			CASE WHEN o.operation_id IS NULL THEN 'missing'
				WHEN NOT scope.matches THEN 'admission_mismatch'
				WHEN o.status IN ('queued','awaiting_approval') THEN 'undispatched'
				WHEN o.status IN ('applying','observing','needs_review') THEN 'pending_readback'
				WHEN o.status<>e.status THEN 'terminal_mismatch'
				WHEN latest.status IS DISTINCT FROM e.status OR
					latest.recorded_at NOT BETWEEN o.created_at AND transaction_timestamp() THEN 'terminal_event_mismatch'
				WHEN e.provider_request_id IS NOT NULL AND COALESCE(o.provider_request_id,'')<>e.provider_request_id THEN 'receipt_mismatch'
				ELSE 'matched' END AS state
		FROM expected AS e LEFT JOIN cmp_instance_operations AS o USING(operation_id)
		CROSS JOIN LATERAL (SELECT (o.tenant_id,o.project_id,o.account_id,o.region,o.action,o.created_at)
			IS NOT DISTINCT FROM (e.tenant,e.project,e.account,e.region,e.action,e.accepted_at)
			AND (e.resource_kind IS NULL OR e.resource_kind=o.resource_kind)
			AND (e.asset_id IS NULL OR e.asset_id='' OR e.asset_id=COALESCE(o.external_id,''))
			AND (e.volume_id IS NULL OR e.volume_id=COALESCE(o.volume_id,'')) AS matches) AS scope
		LEFT JOIN LATERAL (
			SELECT event.status,event.recorded_at FROM cmp_instance_operation_events AS event
			WHERE event.operation_id=o.operation_id AND scope.matches AND o.status=e.status
			ORDER BY event.event_id DESC LIMIT 1
		) AS latest ON true
		UNION ALL
		SELECT o.operation_id,o.tenant_id,o.project_id,o.account_id,o.region,o.action,'',o.status,
			COALESCE(o.provider_request_id,'')<>'','uncovered'
		FROM cmp_instance_operations AS o WHERE o.created_at<=$3 AND
			(o.created_at>=$2 OR o.updated_at>=(SELECT recorded_at FROM cmp_operation_recovery_fence_events
				WHERE generation=$4 AND action='freeze'))
			AND NOT EXISTS(SELECT FROM expected AS e WHERE e.operation_id=o.operation_id)
	)
`

func recoveryAdmissionCounts(ctx context.Context, tx *sql.Tx, proof RecoveryProof, expected string) (counts map[string]int64, err error) {
	rows, err := tx.QueryContext(ctx, recoveryAdmissionComparisonSQL+`SELECT state,count(*) FROM compared GROUP BY state`,
		expected, proof.CoverageFrom, proof.CutoffAt, proof.Generation)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	counts = make(map[string]int64)
	for rows.Next() {
		var state string
		var count int64
		if err := rows.Scan(&state, &count); err != nil {
			return nil, err
		}
		counts[state] = count
	}
	return counts, rows.Err()
}

func verifyRecoveryAdmissions(ctx context.Context, tx *sql.Tx, proof RecoveryProof, expected string) error {
	counts, err := recoveryAdmissionCounts(ctx, tx, proof, expected)
	if err != nil {
		return err
	}
	return recoveryAdmissionIssue(counts)
}

func recoveryAdmissionIssue(counts map[string]int64) error {
	switch {
	case counts["missing"] != 0:
		return ErrRecoveryAdmissionMissing
	case counts["admission_mismatch"] != 0 || counts["terminal_mismatch"] != 0 ||
		counts["terminal_event_mismatch"] != 0 || counts["receipt_mismatch"] != 0:
		return ErrRecoveryAdmissionMismatch
	case counts["uncovered"] != 0:
		return ErrRecoveryAdmissionUncovered
	case counts["undispatched"] != 0 || counts["pending_readback"] != 0:
		return ErrRecoveryUnresolved
	default:
		return nil
	}
}
