package inventory

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/provider"
)

var (
	ErrClusterClaimsNotFound = errors.New("cluster storage unavailable")
	ErrClusterClaimsChanged  = errors.New("cluster storage snapshot changed")
)

var claimSnapshots = clusterSnapshotSource{
	table: "cmp_cluster_claims", column: "claims",
	maxRows: provider.MaxClusterClaims, maxBytes: 2 << 20,
	notFound: ErrClusterClaimsNotFound, changed: ErrClusterClaimsChanged, siteOwnerOnly: true,
}

type ClusterClaimsPage struct {
	ClusterSnapshotInfo
	Claims []provider.ClusterClaim `json:"claims"`
}

func (s Store) PrepareClusterClaims(ctx context.Context, key Key, id string, revision int64, reader provider.ClusterStorageReader) (func(context.Context, *sql.Tx) error, error) {
	return prepareClusterSnapshot(ctx, s, key, id, revision, claimSnapshots, reader.ReadClusterClaims, provider.NormalizeClusterClaims)
}

func (s Store) ReadClusterClaims(ctx context.Context, token string, q ClusterSnapshotQuery) (ClusterClaimsPage, error) {
	info, items, err := readClusterSnapshot[provider.ClusterClaim](ctx, s, token, q, claimSnapshots)
	return ClusterClaimsPage{ClusterSnapshotInfo: info, Claims: items}, err
}
