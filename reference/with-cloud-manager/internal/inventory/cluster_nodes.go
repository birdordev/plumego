package inventory

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/provider"
)

var (
	ErrClusterNodesNotFound = errors.New("cluster nodes unavailable")
	ErrClusterNodesChanged  = errors.New("cluster node snapshot changed")
)

var nodeSnapshots = clusterSnapshotSource{
	table: "cmp_cluster_nodes", column: "nodes",
	maxRows: provider.MaxClusterNodes, maxBytes: 2 << 20,
	notFound: ErrClusterNodesNotFound, changed: ErrClusterNodesChanged, siteOwnerOnly: true,
}

type ClusterNodesPage struct {
	ClusterSnapshotInfo
	Nodes []provider.ClusterNode `json:"nodes"`
}

func (s Store) PrepareClusterNodes(ctx context.Context, key Key, id string, revision int64, adapter provider.ClusterNodeReader) (func(context.Context, *sql.Tx) error, error) {
	return prepareClusterSnapshot(ctx, s, key, id, revision, nodeSnapshots, adapter.ReadClusterNodes, provider.NormalizeClusterNodes)
}

func (s Store) ReadClusterNodes(ctx context.Context, token string, q ClusterSnapshotQuery) (ClusterNodesPage, error) {
	info, items, err := readClusterSnapshot[provider.ClusterNode](ctx, s, token, q, nodeSnapshots)
	return ClusterNodesPage{ClusterSnapshotInfo: info, Nodes: items}, err
}
