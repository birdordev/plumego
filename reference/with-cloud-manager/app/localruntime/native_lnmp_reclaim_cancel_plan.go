package localruntime

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const nativeReclaimCancelKind = "site-native-lnmp-reclaim-cancel"
const nativeReclaimCancelled = "lnmp_reclaim_cancelled"
const nativeReclaimCancelNotDispatched = "lnmp_reclaim_cancel_not_dispatched"
const nativeReclaimCancelTooLate = "lnmp_reclaim_cancel_too_late"

type nativeReclaimCancelInput struct {
	ID       string `json:"id"`
	Approval string `json:"approval_sha256"`
}

func (op Operation) nativeReclaimCancelPlan() (OperationPlan, bool) {
	manifest, valid := op.nativeReclaimManifest()
	if !valid {
		return OperationPlan{}, false
	}
	plan := OperationPlan{Kind: nativeReclaimCancelKind, Action: "cancel-reclaim", Target: manifest.Application,
		Resource: op.ID, Source: manifest.RecoveryPoint, ArtifactSHA256: op.Plan.SHA256,
		Generation: manifest.RecoverySHA, BaselineSHA256: manifest.ReclaimTreeSHA}
	plan.SHA256 = plan.nativeReclaimCancelFingerprint()
	return plan, true
}

func (p OperationPlan) nativeReclaimCancelFingerprint() string {
	return digest([]byte(strings.Join([]string{"site-native-lnmp-reclaim-cancel-v1", p.Target, p.Resource, p.Source,
		p.ArtifactSHA256, p.Generation, p.BaselineSHA256}, "\x00")))
}

func (p OperationPlan) validNativeReclaimCancel() bool {
	return p.Action == "cancel-reclaim" && validLabel.MatchString(p.Resource) && validLabel.MatchString(p.Source) &&
		validSHA(p.ArtifactSHA256) && validSHA(p.Generation) && validSHA(p.BaselineSHA256) &&
		p.Manifest == "" && p.Size == 0 && p.Origin == "" && p.Version == "" && p.SHA256 == p.nativeReclaimCancelFingerprint()
}

func (p OperationPlan) matchesReclaimObservation(proof delivery.NativeLNMPReclaimObservation) bool {
	return proof.Valid() && proof.Site == p.Target && proof.RecoveryPoint == p.Source && proof.ApprovalSHA == p.ArtifactSHA256 &&
		proof.RecoverySHA == p.Generation && proof.TreeSHA == p.BaselineSHA256
}

func checkNativeReclaimCancel(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, p OperationPlan, allowCancelled bool) error {
	original, err := readOperation(ctx, tx, scope, connector, p.Resource)
	if err != nil {
		return err
	}
	expected, valid := original.nativeReclaimCancelPlan()
	if !valid || p != expected {
		return ErrConflict
	}
	var state string
	err = tx.QueryRowContext(ctx, `SELECT state FROM cmp_local_native_lnmp_reclaim_status`+operationKey,
		scope.Tenant, scope.Project, connector, original.ID).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) || err == nil && state != "scheduled" && (!allowCancelled || state != "cancelled") {
		return ErrConflict
	}
	return err
}

func (s Store) requestNativeReclaimCancel(ctx context.Context, token string, scope identity.Scope, connector, original string, input nativeReclaimCancelInput) (Operation, error) {
	if !validLabel.MatchString(input.ID) || input.ID == original || !validSHA(input.Approval) {
		return Operation{}, ErrInvalid
	}
	var result Operation
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectPermission(ctx, tx, token, scope, identity.Manage)
		if err != nil {
			return err
		}
		conn, err := readConnector(ctx, tx, scope, connector)
		if err != nil {
			return err
		}
		if conn.Status == "revoked" {
			return ErrConflict
		}
		retirement, err := readOperation(ctx, tx, scope, connector, original)
		if err != nil {
			return err
		}
		plan, valid := retirement.nativeReclaimCancelPlan()
		if !valid || plan.ArtifactSHA256 != input.Approval {
			return ErrConflict
		}
		request := OperationInput{ID: input.ID, Plan: plan}
		existing, err := readMatchingLocalOperation(ctx, tx, actor, connector, request)
		if err == nil {
			result = existing
			return nil
		}
		if !errors.Is(err, ErrMissing) {
			return err
		}
		if err := checkNativeReclaimCancel(ctx, tx, scope, connector, plan, false); err != nil {
			return err
		}
		var pending bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM cmp_local_operations`+operationScope+`
			AND plan->>'kind'=$4 AND plan->>'resource'=$5 AND
			(status IN ('requested','claimed','uncertain') OR status='approved' AND approved_until>clock_timestamp()))`,
			scope.Tenant, scope.Project, connector, nativeReclaimCancelKind, original).Scan(&pending); err != nil {
			return err
		}
		if pending {
			return ErrConflict
		}
		result, _, err = insertLocalOperation(ctx, tx, actor, connector, request)
		return err
	})
	return result, err
}
