package commands

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
)

const clusterVerificationPageSize = 100

type clusterVerificationScope struct {
	Tenant  string `json:"tenant"`
	Project string `json:"project"`
	Account string `json:"account"`
	Region  string `json:"region"`
	Cluster string `json:"cluster"`
}

func (s clusterVerificationScope) valid(tenant, project string) bool {
	return s.Tenant == tenant && s.Project == project && models.ValidRequestSegment(s.Account) &&
		models.ValidRequestSegment(s.Region) && len(s.Region) <= 128 &&
		models.ValidRequestSegment(s.Cluster) && len(s.Cluster) <= 128
}

func (s clusterVerificationScope) target(project *url.URL, collection string) *url.URL {
	target := project.JoinPath("assets", "kubernetes-clusters", url.PathEscape(s.Cluster), collection)
	target.RawQuery = url.Values{"account": {s.Account}, "region": {s.Region}}.Encode()
	return target
}

func readVerifiedClusterPages[T, Page any](ctx context.Context, target *url.URL, token string,
	transport http.RoundTripper, maxRows int, unpack func(Page) (inventory.ClusterSnapshotInfo, []T),
) (inventory.ClusterSnapshotInfo, []T, error) {
	var snapshot inventory.ClusterSnapshotInfo
	items := make([]T, 0)
	query := target.Query()
	query.Set("limit", strconv.Itoa(clusterVerificationPageSize))
	plan := projecthttp.Request{Target: target, Method: http.MethodGet, Status: http.StatusOK}
	invalid := errors.New("invalid or inconsistent cluster snapshot page")
	var payload bytes.Buffer
	for offset := 0; ; {
		target.RawQuery = query.Encode()
		payload.Reset()
		if err := projecthttp.Run(ctx, plan, token, nil, &payload, transport); err != nil {
			return inventory.ClusterSnapshotInfo{}, nil, err
		}
		var page Page
		if !models.DecodeUniqueJSONObject(payload.Bytes(), &page, true) {
			return inventory.ClusterSnapshotInfo{}, nil, invalid
		}
		info, rows := unpack(page)
		if !models.ValidRequestSegment(info.Snapshot) || info.ObservedAt.IsZero() ||
			info.Total < offset || info.Total > maxRows || rows == nil ||
			len(rows) != min(clusterVerificationPageSize, info.Total-offset) {
			return inventory.ClusterSnapshotInfo{}, nil, invalid
		}
		if offset == 0 {
			snapshot = info
			query.Set("snapshot", snapshot.Snapshot)
		} else if info.Snapshot != snapshot.Snapshot || !info.ObservedAt.Equal(snapshot.ObservedAt) || info.Total != snapshot.Total {
			return inventory.ClusterSnapshotInfo{}, nil, invalid
		}
		items = append(items, rows...)
		end := offset + len(rows)
		if end == info.Total {
			if info.NextOffset != 0 {
				return inventory.ClusterSnapshotInfo{}, nil, invalid
			}
			return snapshot, items, nil
		}
		if info.NextOffset != end {
			return inventory.ClusterSnapshotInfo{}, nil, invalid
		}
		offset = end
		query.Set("offset", strconv.Itoa(offset))
	}
}
