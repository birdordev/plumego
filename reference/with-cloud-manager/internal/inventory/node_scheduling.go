package inventory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

func CheckSiteNodeOwner(ctx context.Context, tx *sql.Tx, target MutationTarget, project string) error {
	if target.Provider != provider.KubernetesSite {
		return identity.ErrForbidden
	}
	var owner string
	err := tx.QueryRowContext(ctx, `SELECT a.project_id FROM cmp_inventory_scopes AS s
		JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id) WHERE s.scope_id=$1 FOR SHARE OF a`, target.ScopeID).Scan(&owner)
	if err != nil {
		return err
	}
	if owner != project {
		return identity.ErrForbidden
	}
	return nil
}

func CheckNodeSchedulingTarget(ctx context.Context, tx *sql.Tx, target MutationTarget, cluster, snapshot string, change provider.NodeSchedulingChange) error {
	if snapshot != "" && !clusterSnapshotID.MatchString(snapshot) {
		return identity.ErrAccountInvalid
	}
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT item.value FROM cmp_cluster_nodes AS snapshot
		CROSS JOIN LATERAL jsonb_array_elements(snapshot.nodes) AS item(value)
		WHERE (snapshot.scope_id,snapshot.external_id,snapshot.credential_revision)=($1,$2,$3)
		  AND ($4='' OR snapshot.snapshot_id::text=$4)
		  AND (item.value->>'uid',item.value->>'name')=($5,$6)
		FOR SHARE OF snapshot`, target.ScopeID, cluster, target.CredentialRevision, snapshot, change.UID, change.Name).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrAccountStale
	}
	if err != nil {
		return err
	}
	var node provider.ClusterNode
	if err := json.Unmarshal(raw, &node); err != nil {
		return err
	}
	if !node.Valid() || node.Unschedulable == change.Unschedulable || (!change.Unschedulable && node.Ready != "True") {
		return identity.ErrAccountStale
	}
	return nil
}
