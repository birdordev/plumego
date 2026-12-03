package operations

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

type NodeDrainIntent struct {
	provider.NodeDrainTarget
	Fingerprint       string          `json:"fingerprint"`
	Snapshot          string          `json:"snapshot"`
	OwnershipRevision int64           `json:"ownership_revision,string"`
	Steps             []NodeDrainStep `json:"steps,omitempty"`
}

type NodeDrainStep struct {
	NodeDrainPodRef
	Ordinal int    `json:"ordinal"`
	Phase   string `json:"phase"`
	Sends   int    `json:"sends"`
}

type nodeDrainRecord struct {
	NodeDrainIntent
	scopeID  int64
	verified bool
	observer creationObserver
}

func readNodeDrainIntent(ctx context.Context, tx *sql.Tx, id string, includeSteps bool) (nodeDrainRecord, error) {
	var row nodeDrainRecord
	err := tx.QueryRowContext(ctx, `SELECT i.node_uid,i.node_name,i.plan_fingerprint,i.admission_snapshot_id::text,o.ownership_revision,
		o.scope_id,i.plan_verified_at IS NOT NULL,i.observation_reviewer,i.observation_membership_revision,i.observation_credential_revision
		FROM cmp_node_drain_intents AS i JOIN cmp_instance_operations AS o USING(operation_id) WHERE i.operation_id=$1`, id).
		Scan(&row.UID, &row.Name, &row.Fingerprint, &row.Snapshot, &row.OwnershipRevision,
			&row.scopeID, &row.verified, &row.observer.principal, &row.observer.membership, &row.observer.credential)
	if err != nil || !includeSteps {
		return row, err
	}
	row.Steps, err = readNodeDrainSteps(ctx, tx, id)
	return row, err
}

func readNodeDrainSteps(ctx context.Context, tx *sql.Tx, id string) (_ []NodeDrainStep, retErr error) {
	rows, err := tx.QueryContext(ctx, `SELECT ordinal,namespace,pod_name,pod_uid,phase,sends
		FROM cmp_node_drain_steps WHERE operation_id=$1 ORDER BY ordinal`, id)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	steps := make([]NodeDrainStep, 0)
	for rows.Next() {
		var step NodeDrainStep
		if err := rows.Scan(&step.Ordinal, &step.Namespace, &step.Name, &step.UID, &step.Phase, &step.Sends); err != nil {
			return nil, err
		}
		steps = append(steps, step)
	}
	return steps, rows.Err()
}

func checkNodeDrain(ctx context.Context, tx *sql.Tx, w *work) error {
	row, err := readNodeDrainIntent(ctx, tx, w.ID, false)
	if err != nil {
		return err
	}
	target, beforeWrite, err := resolveApprovedAssetChange(ctx, tx, w, row.scopeID, row.observer, provider.KubernetesCluster)
	if err != nil {
		return err
	}
	if !row.Valid() {
		return identity.ErrAccountStale
	}
	if err := inventory.CheckSiteNodeOwner(ctx, tx, target, w.actor.Project); err != nil {
		return err
	}
	if beforeWrite {
		return inventory.CheckNodeDrainTarget(ctx, tx, target, w.AssetID, "", row.NodeDrainTarget)
	}
	return nil
}

func matchesNodeDrainPlan(plan nodeDrainRecord, live provider.NodeDrainPreview) bool {
	if !live.Cordoned || live.Node != plan.NodeDrainTarget || live.Fingerprint != plan.Fingerprint || live.OutsideScope != 0 {
		return false
	}
	index := 0
	for _, pod := range live.Pods {
		if pod.Disposition == provider.DrainSkipped {
			continue
		}
		eligible := pod.Disposition == provider.DrainEligible ||
			(pod.Disposition == provider.DrainBlocked && pod.Reason == "disruption_budget_exhausted")
		if !eligible ||
			index >= len(plan.Steps) || plan.Steps[index].NodeDrainPodRef != (NodeDrainPodRef{Namespace: pod.Namespace, Name: pod.Name, UID: pod.UID}) {
			return false
		}
		index++
	}
	return index == len(plan.Steps) && index != 0
}
