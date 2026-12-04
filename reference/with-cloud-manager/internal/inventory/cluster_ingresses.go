package inventory

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/provider"
)

var (
	ErrClusterIngressesNotFound = errors.New("cluster ingresses unavailable")
	ErrClusterIngressesChanged  = errors.New("cluster ingress snapshot changed")
)

var ingressSnapshots = clusterSnapshotSource{
	table: "cmp_cluster_ingresses", column: "ingresses",
	maxRows: provider.MaxClusterIngresses, maxBytes: 4 << 20,
	notFound: ErrClusterIngressesNotFound, changed: ErrClusterIngressesChanged, siteOwnerOnly: true,
}

type ClusterIngressesPage struct {
	ClusterSnapshotInfo
	Ingresses []provider.ClusterIngress `json:"ingresses"`
}

func (s Store) PrepareClusterIngresses(ctx context.Context, key Key, id string, revision int64, reader provider.ClusterIngressReader) (func(context.Context, *sql.Tx) error, error) {
	return prepareClusterSnapshot(ctx, s, key, id, revision, ingressSnapshots, reader.ReadClusterIngresses, provider.NormalizeClusterIngresses)
}

func (s Store) ReadClusterIngresses(ctx context.Context, token string, q ClusterSnapshotQuery) (ClusterIngressesPage, error) {
	info, items, err := readClusterSnapshot[provider.ClusterIngress](ctx, s, token, q, ingressSnapshots)
	return ClusterIngressesPage{ClusterSnapshotInfo: info, Ingresses: items}, err
}
