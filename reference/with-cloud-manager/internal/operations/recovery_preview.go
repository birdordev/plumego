package operations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"
)

const MaxRecoveryPreviewPageSize = 1000

type RecoveryPreview struct {
	Fence        RecoveryFence     `json:"fence"`
	CheckedAt    time.Time         `json:"checked_at"`
	CoverageFrom time.Time         `json:"coverage_from"`
	Evidence     string            `json:"evidence_ref"`
	ProofSHA256  string            `json:"proof_sha256"`
	Counts       map[string]int64  `json:"counts"`
	Findings     []RecoveryFinding `json:"findings"`
	NextAfter    string            `json:"next_after,omitempty"`
	ReadyToThaw  bool              `json:"ready_to_thaw"`
}

type RecoveryFinding struct {
	ID              string `json:"operation_id"`
	Tenant          string `json:"tenant"`
	Project         string `json:"project"`
	Account         string `json:"account"`
	Region          string `json:"region"`
	Action          string `json:"action"`
	ExpectedStatus  string `json:"expected_status,omitempty"`
	RestoredStatus  string `json:"restored_status,omitempty"`
	ReceiptRecorded bool   `json:"provider_receipt_recorded"`
	State           string `json:"state"`
}

func (s Store) PreviewRecoveryDispatch(ctx context.Context, proof RecoveryProof, digest [sha256.Size]byte, after string, limit int) (RecoveryPreview, error) {
	if (after != "" && !operationKey.MatchString(after)) || limit < 1 || limit > MaxRecoveryPreviewPageSize {
		return RecoveryPreview{}, ErrInvalid
	}
	expected, err := recoveryProofInput(proof, digest)
	if err != nil {
		return RecoveryPreview{}, err
	}
	report := RecoveryPreview{CoverageFrom: proof.CoverageFrom.UTC(), Evidence: proof.Evidence, ProofSHA256: hex.EncodeToString(digest[:])}
	err = dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		fence, err := readRecoveryFence(ctx, tx)
		if err != nil {
			return err
		}
		if !fence.Frozen || !proof.matchesFence(fence) {
			return ErrConflict
		}
		if err := requireUnusedThawReference(ctx, tx, proof.Evidence); err != nil {
			return err
		}
		report.Fence = fence
		if err := tx.QueryRowContext(ctx, `SELECT transaction_timestamp()`).Scan(&report.CheckedAt); err != nil {
			return err
		}
		report.CheckedAt = report.CheckedAt.UTC()
		report.Counts, err = recoveryAdmissionCounts(ctx, tx, proof, expected)
		if err != nil {
			return err
		}
		report.ReadyToThaw = fence.Undispatched == 0 && fence.PendingReadback == 0 && recoveryAdmissionIssue(report.Counts) == nil
		report.Findings, report.NextAfter, err = loadRecoveryFindings(ctx, tx, proof, expected, after, limit)
		return err
	})
	if err != nil {
		return RecoveryPreview{}, err
	}
	return report, nil
}

func loadRecoveryFindings(ctx context.Context, tx *sql.Tx, proof RecoveryProof, expected, after string, limit int) (findings []RecoveryFinding, next string, err error) {
	rows, err := tx.QueryContext(ctx, recoveryAdmissionComparisonSQL+`SELECT operation_id,tenant,project,account,region,action,
		expected_status,restored_status,receipt_recorded,state FROM compared WHERE state<>'matched' AND operation_id COLLATE "C">$5
		ORDER BY operation_id COLLATE "C" LIMIT $6`, expected, proof.CoverageFrom, proof.CutoffAt, proof.Generation, after, limit+1)
	if err != nil {
		return nil, "", err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	findings = make([]RecoveryFinding, 0, limit)
	for rows.Next() {
		var item RecoveryFinding
		if err := rows.Scan(&item.ID, &item.Tenant, &item.Project, &item.Account, &item.Region, &item.Action,
			&item.ExpectedStatus, &item.RestoredStatus, &item.ReceiptRecorded, &item.State); err != nil {
			return nil, "", err
		}
		if len(findings) == limit {
			next = findings[len(findings)-1].ID
			break
		}
		findings = append(findings, item)
	}
	return findings, next, rows.Err()
}
