package provider

import (
	"cmp"
	"context"
	"slices"
	"time"
)

const MaxCacheBackups = 5000
const CacheBackupWindow = 30 * 24 * time.Hour

type CacheBackup struct {
	ID         string     `json:"id"`
	Scope      string     `json:"scope"`
	Mode       string     `json:"mode"`
	Status     string     `json:"status"`
	StartedAt  time.Time  `json:"started_at"`
	EndedAt    *time.Time `json:"ended_at,omitempty"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	SizeBytes  *int64     `json:"size_bytes,omitempty,string"`
	Restorable *bool      `json:"restorable,omitempty"`
}

type CacheBackupReader interface {
	ReadCacheBackups(context.Context, Scope, string, CacheDetails, time.Time) ([]CacheBackup, error)
}

func ValidCacheBackupTarget(vendor, id string, details CacheDetails) bool {
	if !cacheAssetID.MatchString(id) || details.Engine != "redis" {
		return false
	}
	switch vendor {
	case TencentCVM:
		return details.Product == TencentRedis
	case AlibabaECS:
		return details.Product == AlibabaTair
	case HuaweiECS:
		return details.Product == HuaweiDCS
	default:
		return false
	}
}

func NormalizeCacheBackups(rows []CacheBackup, end time.Time) error {
	if end.IsZero() || rows == nil || len(rows) > MaxCacheBackups {
		return &Failure{Kind: InvalidResponse}
	}
	start := end.Add(-CacheBackupWindow)
	seen := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if _, exists := seen[row.ID]; exists || !cacheAssetID.MatchString(row.ID) ||
			row.StartedAt.Before(start) || row.StartedAt.After(end) ||
			(row.EndedAt != nil && row.EndedAt.Before(row.StartedAt)) ||
			(row.ExpiresAt != nil && row.ExpiresAt.Before(row.StartedAt)) ||
			(row.SizeBytes != nil && *row.SizeBytes < 0) ||
			!slices.Contains([]string{"instance", "node", "cluster"}, row.Scope) ||
			!slices.Contains([]string{"automatic", "manual", "configuration", "unknown"}, row.Mode) ||
			!slices.Contains([]string{"ready", "pending", "failed", "expired", "deleted", "locked", "exporting", "unknown"}, row.Status) ||
			(row.Restorable != nil && *row.Restorable && (row.Scope == "node" || row.Status != "ready")) {
			return &Failure{Kind: InvalidResponse}
		}
		seen[row.ID] = struct{}{}
	}
	slices.SortFunc(rows, func(a, b CacheBackup) int {
		return cmp.Or(b.StartedAt.Compare(a.StartedAt), cmp.Compare(a.ID, b.ID))
	})
	return nil
}
