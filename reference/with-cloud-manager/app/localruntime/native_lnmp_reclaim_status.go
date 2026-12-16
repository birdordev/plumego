package localruntime

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const NativeLNMPReclaimStatusMigration = "0476_local_native_lnmp_reclaim_status"
const nativeReclaimPageSize = 32

type nativeReclaimWork struct {
	Operation string `json:"operation_id"`
	Point     string `json:"recovery_point"`
	Approval  string `json:"approval_sha256"`
}

type nativeReclaimWorkPage struct {
	Items []nativeReclaimWork `json:"items"`
	Next  string              `json:"next,omitempty"`
}

type nativeReclaimReport struct {
	Operation string `json:"operation_id"`
	delivery.NativeLNMPReclaimObservation
}

type nativeReclaimStatus struct {
	State        string                     `json:"state"`
	NotBefore    time.Time                  `json:"not_before"`
	ObservedAt   *time.Time                 `json:"observed_at,omitempty"`
	Cancellation *nativeReclaimCancellation `json:"cancellation,omitempty"`
}

type nativeReclaimCancellation struct {
	ID            string     `json:"id"`
	Status        string     `json:"status"`
	ApprovedUntil *time.Time `json:"approved_until,omitempty"`
}

func (op Operation) nativeReclaimManifest() (delivery.GatewayRetirementManifest, bool) {
	if op.Status != operationSucceeded || op.Receipt == nil || op.Receipt.State != "retired" ||
		op.Plan.Kind != "site-gateway" || op.Plan.Action != "retire" {
		return delivery.GatewayRetirementManifest{}, false
	}
	manifest, err := delivery.ParseGatewayRetirementManifest(op.Plan.Manifest)
	return manifest, err == nil && manifest.ReclaimTreeSHA != ""
}

func (s Store) nativeReclaimWork(ctx context.Context, token string, scope identity.Scope, id, after string) (nativeReclaimWorkPage, error) {
	page := nativeReclaimWorkPage{Items: []nativeReclaimWork{}}
	err := s.withAgent(ctx, token, scope, id, func(tx *sql.Tx, _ identity.Scope) (retErr error) {
		rows, err := tx.QueryContext(ctx, `SELECT o.operation_id, o.plan->>'sha256', COALESCE(o.plan->>'manifest','')
			FROM cmp_local_operations o LEFT JOIN cmp_local_native_lnmp_reclaim_status r USING (tenant_id,project_id,connector_id,operation_id)
			WHERE (o.tenant_id,o.project_id,o.connector_id)=($1,$2,$3) AND o.operation_id>$4
			AND o.status='succeeded' AND o.plan->>'kind'='site-gateway' AND o.plan->>'action'='retire' AND o.receipt->>'state'='retired'
			AND (r.state IS NULL OR r.state IN ('scheduled','reclaiming'))
			ORDER BY o.operation_id LIMIT $5`, scope.Tenant, scope.Project, id, after, nativeReclaimPageSize)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		count := 0
		for rows.Next() {
			var item nativeReclaimWork
			var raw string
			if err := rows.Scan(&item.Operation, &item.Approval, &raw); err != nil {
				return err
			}
			count++
			if count == nativeReclaimPageSize {
				page.Next = item.Operation
			}
			// Legacy gateway retirements have no recovery manifest.
			if raw == "" {
				continue
			}
			manifest, err := delivery.ParseGatewayRetirementManifest(raw)
			if err != nil {
				return err
			}
			if manifest.ReclaimTreeSHA != "" {
				item.Point = manifest.RecoveryPoint
				page.Items = append(page.Items, item)
			}
		}
		return rows.Err()
	})
	return page, err
}

func (s Store) publishNativeReclaims(ctx context.Context, token string, scope identity.Scope, id string, reports []nativeReclaimReport) error {
	if len(reports) == 0 || len(reports) > nativeReclaimPageSize {
		return ErrInvalid
	}
	seen := make(map[string]struct{}, len(reports))
	for _, report := range reports {
		if _, duplicate := seen[report.Operation]; duplicate || !validLabel.MatchString(report.Operation) || !report.Valid() {
			return ErrInvalid
		}
		seen[report.Operation] = struct{}{}
	}
	return s.withAgent(ctx, token, scope, id, func(tx *sql.Tx, actor identity.Scope) error {
		var now time.Time
		if err := tx.QueryRowContext(ctx, `SELECT statement_timestamp()`).Scan(&now); err != nil {
			return err
		}
		for _, report := range reports {
			op, err := readOperation(ctx, tx, scope, id, report.Operation)
			if err != nil {
				return err
			}
			if err := recordNativeReclaimObservation(ctx, tx, actor, id, op, report.NativeLNMPReclaimObservation, now); err != nil {
				return err
			}
		}
		return nil
	})
}

func recordNativeReclaimObservation(ctx context.Context, tx *sql.Tx, actor identity.Scope, id string, op Operation,
	report delivery.NativeLNMPReclaimObservation, now time.Time,
) error {
	manifest, valid := op.nativeReclaimManifest()
	if !valid || report.Site != manifest.Application || report.RecoveryPoint != manifest.RecoveryPoint ||
		report.ApprovalSHA != op.Plan.SHA256 || report.RecoverySHA != manifest.RecoverySHA || report.TreeSHA != manifest.ReclaimTreeSHA ||
		report.NotBefore.Before(manifest.ProtectUntil) ||
		(report.State == "reclaimed" || report.State == "reclaiming") && now.Before(manifest.ProtectUntil) {
		return ErrConflict
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO cmp_local_native_lnmp_reclaim_status AS r
		(tenant_id,project_id,connector_id,operation_id,state,not_before,observed_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (tenant_id,project_id,connector_id,operation_id) DO UPDATE
		SET state=EXCLUDED.state,not_before=GREATEST(r.not_before,EXCLUDED.not_before),observed_at=EXCLUDED.observed_at
		WHERE r.state='scheduled' OR r.state='reclaiming' AND EXCLUDED.state IN ('reclaiming','reclaimed')
		   OR r.state=EXCLUDED.state`, actor.Tenant, actor.Project, id, op.ID, report.State, report.NotBefore, now)
	return err
}

func (s Store) readNativeReclaimStatus(ctx context.Context, token string, scope identity.Scope, id, key string) (nativeReclaimStatus, error) {
	var result nativeReclaimStatus
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) error {
		op, err := readOperation(ctx, tx, scope, id, key)
		if err != nil {
			return err
		}
		manifest, valid := op.nativeReclaimManifest()
		if !valid {
			return ErrMissing
		}
		err = tx.QueryRowContext(ctx, `SELECT state,not_before,observed_at FROM cmp_local_native_lnmp_reclaim_status`+
			operationKey, scope.Tenant, scope.Project, id, key).Scan(&result.State, &result.NotBefore, &result.ObservedAt)
		if errors.Is(err, sql.ErrNoRows) {
			result = nativeReclaimStatus{State: "unobserved", NotBefore: manifest.ProtectUntil}
			return nil
		}
		if err != nil {
			return err
		}
		var cancellation nativeReclaimCancellation
		err = tx.QueryRowContext(ctx, `SELECT operation_id,status,approved_until FROM cmp_local_operations`+operationScope+`
			AND plan->>'kind'=$4 AND plan->>'resource'=$5 AND plan->>'artifact_sha256'=$6
			ORDER BY created_at DESC,operation_id DESC LIMIT 1`, scope.Tenant, scope.Project, id, nativeReclaimCancelKind, key, op.Plan.SHA256).
			Scan(&cancellation.ID, &cancellation.Status, &cancellation.ApprovedUntil)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		result.Cancellation = &cancellation
		return nil
	})
	return result, err
}
