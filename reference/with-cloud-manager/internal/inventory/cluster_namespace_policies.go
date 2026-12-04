package inventory

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/provider"
)

var (
	ErrClusterNamespacePoliciesNotFound = errors.New("cluster namespace policies unavailable")
	ErrClusterNamespacePoliciesChanged  = errors.New("cluster namespace policy snapshot changed")
)

var namespacePolicySnapshots = clusterSnapshotSource{
	table: "cmp_cluster_namespace_policies", column: "policies",
	maxRows: provider.MaxClusterNamespacePolicies, maxBytes: 4 << 20,
	notFound: ErrClusterNamespacePoliciesNotFound, changed: ErrClusterNamespacePoliciesChanged, siteOwnerOnly: true,
}

type ClusterNamespacePoliciesPage struct {
	ClusterSnapshotInfo
	Policies []provider.ClusterNamespacePolicy `json:"policies"`
}

func (s Store) PrepareClusterNamespacePolicies(ctx context.Context, key Key, id string, revision int64, reader provider.ClusterNamespacePolicyReader) (func(context.Context, *sql.Tx) error, error) {
	return prepareClusterSnapshot(ctx, s, key, id, revision, namespacePolicySnapshots, reader.ReadClusterNamespacePolicies, provider.NormalizeClusterNamespacePolicies)
}

func (s Store) ReadClusterNamespacePolicies(ctx context.Context, token string, q ClusterSnapshotQuery) (ClusterNamespacePoliciesPage, error) {
	info, items, err := readClusterSnapshot[provider.ClusterNamespacePolicy](ctx, s, token, q, namespacePolicySnapshots)
	return ClusterNamespacePoliciesPage{ClusterSnapshotInfo: info, Policies: items}, err
}
