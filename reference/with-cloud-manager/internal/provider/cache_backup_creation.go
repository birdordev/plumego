package provider

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var huaweiCacheBackupID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
var cacheBackupMarker = regexp.MustCompile(`^cmp-backup-[A-Z2-7]{26}$`)

type CacheBackupCreate struct {
	ID, Marker string
}

func (c CacheBackupCreate) ValidFor(vendor string) bool {
	return ValidCacheBackupSource(vendor, c.ID) && cacheBackupMarker.MatchString(c.Marker)
}

func ValidCacheBackupSource(vendor, id string) bool {
	switch vendor {
	case HuaweiECS:
		return huaweiCacheBackupID.MatchString(id)
	case TencentCVM:
		return len(id) > len("crs-") && strings.HasPrefix(id, "crs-") && cacheAssetID.MatchString(id)
	default:
		return false
	}
}

func ValidCacheBackupID(vendor, id string) bool {
	switch vendor {
	case HuaweiECS:
		return huaweiCacheBackupID.MatchString(id)
	case TencentCVM:
		return cacheAssetID.MatchString(id)
	default:
		return false
	}
}

func TencentCacheBackupTaskID(receipt string) (int64, bool) {
	id, err := strconv.ParseInt(receipt, 10, 64)
	return id, err == nil && id > 0 && strconv.FormatInt(id, 10) == receipt
}

type CacheBackupCreator interface {
	PrepareCacheBackup(context.Context, Scope, CacheBackupCreate) (func(context.Context) (string, error), error)
	ObserveCacheBackup(context.Context, Scope, CacheBackupCreate, time.Time, string) (ActionResult, string, error)
}
