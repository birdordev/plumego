package inventory

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/provider"
)

var (
	ErrClusterServicesNotFound = errors.New("cluster services unavailable")
	ErrClusterServicesChanged  = errors.New("cluster service snapshot changed")
)

var serviceSnapshots = clusterSnapshotSource{
	table: "cmp_cluster_services", column: "services",
	maxRows: provider.MaxClusterServices, maxBytes: 4 << 20,
	notFound: ErrClusterServicesNotFound, changed: ErrClusterServicesChanged, siteOwnerOnly: true,
}

type ClusterServicesPage struct {
	ClusterSnapshotInfo
	Services []provider.ClusterService `json:"services"`
}

func (s Store) PrepareClusterServices(ctx context.Context, key Key, id string, revision int64, reader provider.ClusterServiceReader) (func(context.Context, *sql.Tx) error, error) {
	return prepareClusterSnapshot(ctx, s, key, id, revision, serviceSnapshots, reader.ReadClusterServices, provider.NormalizeClusterServices)
}

func (s Store) ReadClusterServices(ctx context.Context, token string, q ClusterSnapshotQuery) (ClusterServicesPage, error) {
	info, items, err := readClusterSnapshot[provider.ClusterService](ctx, s, token, q, serviceSnapshots)
	return ClusterServicesPage{ClusterSnapshotInfo: info, Services: items}, err
}
