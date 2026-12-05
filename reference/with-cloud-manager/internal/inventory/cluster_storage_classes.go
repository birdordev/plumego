package inventory

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/provider"
)

var (
	ErrClusterStorageClassesNotFound = errors.New("cluster storage classes unavailable")
	ErrClusterStorageClassesChanged  = errors.New("cluster storage class snapshot changed")
)

var storageClassSnapshots = clusterSnapshotSource{
	table: "cmp_cluster_storage_classes", column: "classes",
	maxRows: provider.MaxClusterStorageClasses, maxBytes: 1 << 20,
	notFound: ErrClusterStorageClassesNotFound, changed: ErrClusterStorageClassesChanged, siteOwnerOnly: true,
}

type ClusterStorageClassesPage struct {
	ClusterSnapshotInfo
	Classes []provider.ClusterStorageClass `json:"classes"`
}

func (s Store) PrepareClusterStorageClasses(ctx context.Context, key Key, id string, revision int64, reader provider.ClusterStorageClassReader) (func(context.Context, *sql.Tx) error, error) {
	return prepareClusterSnapshot(ctx, s, key, id, revision, storageClassSnapshots, reader.ReadClusterStorageClasses, provider.NormalizeClusterStorageClasses)
}

func (s Store) ReadClusterStorageClasses(ctx context.Context, token string, q ClusterSnapshotQuery) (ClusterStorageClassesPage, error) {
	info, items, err := readClusterSnapshot[provider.ClusterStorageClass](ctx, s, token, q, storageClassSnapshots)
	return ClusterStorageClassesPage{ClusterSnapshotInfo: info, Classes: items}, err
}
