package inventory

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/provider"
)

var (
	ErrClusterWorkloadPoliciesNotFound = errors.New("cluster workload policies unavailable")
	ErrClusterWorkloadPoliciesChanged  = errors.New("cluster workload policy snapshot changed")
)

var workloadPolicySnapshots = clusterSnapshotSource{
	table: "cmp_cluster_workload_policies", column: "policies",
	maxRows: provider.MaxClusterWorkloadPolicies, maxBytes: 1 << 20,
	notFound: ErrClusterWorkloadPoliciesNotFound, changed: ErrClusterWorkloadPoliciesChanged, siteOwnerOnly: true,
}

type ClusterWorkloadPoliciesPage struct {
	ClusterSnapshotInfo
	Policies []provider.ClusterWorkloadPolicy `json:"policies"`
}

func (s Store) PrepareClusterWorkloadPolicies(ctx context.Context, key Key, id string, revision int64, reader provider.ClusterWorkloadPolicyReader) (func(context.Context, *sql.Tx) error, error) {
	return prepareClusterSnapshot(ctx, s, key, id, revision, workloadPolicySnapshots, reader.ReadClusterWorkloadPolicies, provider.NormalizeClusterWorkloadPolicies)
}

func (s Store) ReadClusterWorkloadPolicies(ctx context.Context, token string, q ClusterSnapshotQuery) (ClusterWorkloadPoliciesPage, error) {
	info, items, err := readClusterSnapshot[provider.ClusterWorkloadPolicy](ctx, s, token, q, workloadPolicySnapshots)
	return ClusterWorkloadPoliciesPage{ClusterSnapshotInfo: info, Policies: items}, err
}
