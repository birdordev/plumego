package inventory

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/provider"
)

var (
	ErrClusterNetworkPoliciesNotFound = errors.New("cluster network policies unavailable")
	ErrClusterNetworkPoliciesChanged  = errors.New("cluster network policy snapshot changed")
)

var networkPolicySnapshots = clusterSnapshotSource{
	table: "cmp_cluster_network_policies", column: "policies",
	maxRows: provider.MaxClusterNetworkPolicies, maxBytes: 1 << 20,
	notFound: ErrClusterNetworkPoliciesNotFound, changed: ErrClusterNetworkPoliciesChanged, siteOwnerOnly: true,
}

type ClusterNetworkPoliciesPage struct {
	ClusterSnapshotInfo
	Policies []provider.ClusterNetworkPolicy `json:"policies"`
}

func (s Store) PrepareClusterNetworkPolicies(ctx context.Context, key Key, id string, revision int64, reader provider.ClusterNetworkPolicyReader) (func(context.Context, *sql.Tx) error, error) {
	return prepareClusterSnapshot(ctx, s, key, id, revision, networkPolicySnapshots, reader.ReadClusterNetworkPolicies, provider.NormalizeClusterNetworkPolicies)
}

func (s Store) ReadClusterNetworkPolicies(ctx context.Context, token string, q ClusterSnapshotQuery) (ClusterNetworkPoliciesPage, error) {
	info, items, err := readClusterSnapshot[provider.ClusterNetworkPolicy](ctx, s, token, q, networkPolicySnapshots)
	return ClusterNetworkPoliciesPage{ClusterSnapshotInfo: info, Policies: items}, err
}
