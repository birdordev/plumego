package inventory

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/provider"
)

var (
	ErrClusterVolumeSnapshotsNotFound = errors.New("cluster volume snapshots unavailable")
	ErrClusterVolumeSnapshotsChanged  = errors.New("cluster volume snapshot inventory changed")
)

var volumeSnapshotSource = clusterSnapshotSource{
	table: "cmp_cluster_volume_snapshots", column: "snapshots",
	maxRows: provider.MaxClusterVolumeSnapshots, maxBytes: 1 << 20,
	notFound: ErrClusterVolumeSnapshotsNotFound, changed: ErrClusterVolumeSnapshotsChanged, siteOwnerOnly: true,
}

type ClusterVolumeSnapshotsPage struct {
	ClusterSnapshotInfo
	Snapshots []provider.ClusterVolumeSnapshot `json:"snapshots"`
}

func (s Store) PrepareClusterVolumeSnapshots(ctx context.Context, key Key, id string, revision int64, reader provider.ClusterVolumeSnapshotReader) (func(context.Context, *sql.Tx) error, error) {
	return prepareClusterSnapshot(ctx, s, key, id, revision, volumeSnapshotSource, reader.ReadClusterVolumeSnapshots, provider.NormalizeClusterVolumeSnapshots)
}

func (s Store) ReadClusterVolumeSnapshots(ctx context.Context, token string, q ClusterSnapshotQuery) (ClusterVolumeSnapshotsPage, error) {
	info, items, err := readClusterSnapshot[provider.ClusterVolumeSnapshot](ctx, s, token, q, volumeSnapshotSource)
	return ClusterVolumeSnapshotsPage{ClusterSnapshotInfo: info, Snapshots: items}, err
}
