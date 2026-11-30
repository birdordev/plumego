package operations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/pgstandby"
)

const RecoveryFenceMigration = "0211_operation_recovery_fence"

var ErrRecoveryUnresolved = errors.New("operation recovery has unresolved pre-cutoff operations")

type RecoveryFence struct {
	Generation         int64      `json:"generation"`
	Frozen             bool       `json:"frozen"`
	CutoffAt           *time.Time `json:"cutoff_at,omitempty"`
	FreezeEvidence     string     `json:"freeze_evidence_ref,omitempty"`
	ThawEvidence       string     `json:"thaw_evidence_ref,omitempty"`
	ThawProofSHA256    string     `json:"thaw_proof_sha256,omitempty"`
	VerifiedOperations *int64     `json:"verified_operations,omitempty"`
	Undispatched       int64      `json:"undispatched_before_cutoff"`
	PendingReadback    int64      `json:"pending_readback_before_cutoff"`
}

func (s Store) RecoveryFenceStatus(ctx context.Context) (RecoveryFence, error) {
	var state RecoveryFence
	err := pgstandby.WithPrimaryRead(ctx, s.db, func(tx *sql.Tx) error {
		var err error
		state, err = readRecoveryFence(ctx, tx)
		return err
	})
	if err != nil {
		return RecoveryFence{}, err
	}
	return state, nil
}

func (s Store) FreezeRecoveryDispatch(ctx context.Context, evidence string) (RecoveryFence, error) {
	if !evidenceReference.MatchString(evidence) {
		return RecoveryFence{}, ErrInvalid
	}
	return s.changeRecoveryFence(ctx, func(tx *sql.Tx, current RecoveryFence) error {
		if current.Frozen {
			if current.FreezeEvidence == evidence {
				return nil
			}
			return ErrConflict
		}
		var prior bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM cmp_operation_recovery_fence_events
			WHERE action='freeze' AND evidence_ref=$1)`, evidence).Scan(&prior); err != nil {
			return err
		}
		if prior {
			return ErrConflict
		}
		_, err := tx.ExecContext(ctx, `WITH changed AS (
			UPDATE cmp_operation_recovery_fence SET generation=generation+1,frozen=true,
				cutoff_at=GREATEST(clock_timestamp(),cutoff_at,(SELECT max(created_at) FROM cmp_instance_operations
					WHERE status IN ('queued','awaiting_approval','applying','observing','needs_review')))
			WHERE singleton RETURNING generation
		) INSERT INTO cmp_operation_recovery_fence_events(generation,action,evidence_ref)
		SELECT generation,'freeze',$1 FROM changed`, evidence)
		return err
	})
}

func (s Store) ThawRecoveryDispatch(ctx context.Context, proof RecoveryProof, digest [sha256.Size]byte) (RecoveryFence, error) {
	expected, err := recoveryProofInput(proof, digest)
	if err != nil {
		return RecoveryFence{}, err
	}
	return s.changeRecoveryFence(ctx, func(tx *sql.Tx, current RecoveryFence) error {
		if !proof.matchesFence(current) {
			return ErrConflict
		}
		if !current.Frozen {
			if current.ThawEvidence == proof.Evidence && current.ThawProofSHA256 == hex.EncodeToString(digest[:]) {
				return nil
			}
			return ErrConflict
		}
		if current.Undispatched != 0 || current.PendingReadback != 0 {
			return ErrRecoveryUnresolved
		}
		if err := verifyRecoveryAdmissions(ctx, tx, proof, expected); err != nil {
			return err
		}
		if err := requireUnusedThawReference(ctx, tx, proof.Evidence); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `WITH changed AS (
			UPDATE cmp_operation_recovery_fence SET frozen=false WHERE singleton RETURNING generation
		) INSERT INTO cmp_operation_recovery_fence_events(generation,action,evidence_ref,proof_sha256,verified_operations)
		SELECT generation,'thaw',$1,$2,$3 FROM changed`, proof.Evidence, digest[:], len(proof.ExpectedOperations))
		return err
	})
}

func requireUnusedThawReference(ctx context.Context, tx *sql.Tx, evidence string) error {
	var prior bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM cmp_operation_recovery_fence_events
		WHERE action='thaw' AND evidence_ref=$1)`, evidence).Scan(&prior); err != nil {
		return err
	}
	if prior {
		return ErrConflict
	}
	return nil
}

func (s Store) changeRecoveryFence(ctx context.Context, change func(*sql.Tx, RecoveryFence) error) (RecoveryFence, error) {
	var state RecoveryFence
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		var generation int64
		if err := tx.QueryRowContext(ctx, `SELECT generation FROM cmp_operation_recovery_fence WHERE singleton FOR UPDATE`).Scan(&generation); err != nil {
			return err
		}
		current, err := readRecoveryFence(ctx, tx)
		if err != nil {
			return err
		}
		if err := change(tx, current); err != nil {
			return err
		}
		state, err = readRecoveryFence(ctx, tx)
		return err
	})
	if err != nil {
		return RecoveryFence{}, err
	}
	return state, nil
}

func readRecoveryFence(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (RecoveryFence, error) {
	var state RecoveryFence
	err := db.QueryRowContext(ctx, `SELECT f.generation,f.frozen,f.cutoff_at,
		COALESCE((SELECT evidence_ref FROM cmp_operation_recovery_fence_events WHERE generation=f.generation AND action='freeze'),''),
		COALESCE(thaw.evidence_ref,''),COALESCE(encode(thaw.proof_sha256,'hex'),''),thaw.verified_operations,
		pending.undispatched,pending.readback
		FROM cmp_operation_recovery_fence AS f
		LEFT JOIN cmp_operation_recovery_fence_events AS thaw ON thaw.generation=f.generation AND thaw.action='thaw'
		CROSS JOIN LATERAL (
			SELECT count(*) FILTER (WHERE status IN ('queued','awaiting_approval')) AS undispatched,
				count(*) FILTER (WHERE status IN ('applying','observing','needs_review')) AS readback
			FROM cmp_instance_operations WHERE created_at<=f.cutoff_at
				AND status IN ('queued','awaiting_approval','applying','observing','needs_review')
		) AS pending WHERE f.singleton`).Scan(&state.Generation, &state.Frozen, &state.CutoffAt, &state.FreezeEvidence,
		&state.ThawEvidence, &state.ThawProofSHA256, &state.VerifiedOperations, &state.Undispatched, &state.PendingReadback)
	if state.CutoffAt != nil {
		cutoff := state.CutoffAt.UTC()
		state.CutoffAt = &cutoff
	}
	return state, err
}
