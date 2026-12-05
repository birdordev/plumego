package inventory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

func CheckKubernetesSiteOwner(ctx context.Context, tx *sql.Tx, target MutationTarget, project string) error {
	if target.Provider != provider.KubernetesSite {
		return identity.ErrForbidden
	}
	var owner string
	err := tx.QueryRowContext(ctx, `SELECT a.project_id FROM cmp_inventory_scopes AS s
		JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id) WHERE s.scope_id=$1`, target.ScopeID).Scan(&owner)
	if err != nil {
		return err
	}
	if owner != project {
		return identity.ErrForbidden
	}
	return nil
}

func CheckNodeSchedulingTarget(ctx context.Context, tx *sql.Tx, target MutationTarget, cluster, snapshot string, change provider.NodeSchedulingChange) error {
	node, err := readSiteNode(ctx, tx, target, cluster, snapshot, change.UID, change.Name, true)
	if err != nil {
		return err
	}
	if node.Unschedulable == change.Unschedulable || (!change.Unschedulable && node.Ready != "True") {
		return identity.ErrAccountStale
	}
	return nil
}

func PreviewSiteNodeTarget(ctx context.Context, tx *sql.Tx, actor identity.Scope, account, region, cluster, snapshot string,
	node provider.NodeDrainTarget) (MutationTarget, error) {
	target, err := resolveMutation(ctx, tx, actor, account, region, cluster, provider.KubernetesCluster, true, identity.View, false)
	if err != nil {
		return MutationTarget{}, err
	}
	if err := CheckKubernetesSiteOwner(ctx, tx, target, actor.Project); err != nil {
		return MutationTarget{}, err
	}
	if _, err := readSiteNode(ctx, tx, target, cluster, snapshot, node.UID, node.Name, false); err != nil {
		return MutationTarget{}, err
	}
	return target, nil
}

func CheckNodeDrainTarget(ctx context.Context, tx *sql.Tx, target MutationTarget, cluster, snapshot string, node provider.NodeDrainTarget) error {
	found, err := readSiteNode(ctx, tx, target, cluster, snapshot, node.UID, node.Name, true)
	if err != nil {
		return err
	}
	if !found.Unschedulable {
		return identity.ErrAccountStale
	}
	return nil
}

func readSiteNode(ctx context.Context, tx *sql.Tx, target MutationTarget, cluster, snapshot, uid, name string, lock bool) (provider.ClusterNode, error) {
	if snapshot != "" && !clusterSnapshotID.MatchString(snapshot) {
		return provider.ClusterNode{}, identity.ErrAccountInvalid
	}
	var raw []byte
	query := `SELECT item.value FROM cmp_cluster_nodes AS snapshot
		CROSS JOIN LATERAL jsonb_array_elements(snapshot.nodes) AS item(value)
		WHERE (snapshot.scope_id,snapshot.external_id,snapshot.credential_revision)=($1,$2,$3)
		  AND ($4='' OR snapshot.snapshot_id::text=$4)
		  AND (item.value->>'uid',item.value->>'name')=($5,$6)`
	if lock {
		query += " FOR SHARE OF snapshot"
	}
	err := tx.QueryRowContext(ctx, query, target.ScopeID, cluster, target.CredentialRevision, snapshot, uid, name).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return provider.ClusterNode{}, identity.ErrAccountStale
	}
	if err != nil {
		return provider.ClusterNode{}, err
	}
	var node provider.ClusterNode
	if err := json.Unmarshal(raw, &node); err != nil {
		return provider.ClusterNode{}, err
	}
	if !node.Valid() {
		return provider.ClusterNode{}, identity.ErrAccountStale
	}
	return node, nil
}
