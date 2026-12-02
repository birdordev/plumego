package provider

import (
	"context"
	"regexp"
	"time"
)

var huaweiCacheBackupID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
var cacheBackupMarker = regexp.MustCompile(`^cmp-backup-[A-Z2-7]{26}$`)

type CacheBackupCreate struct {
	ID, Marker string
}

func (c CacheBackupCreate) Valid() bool {
	return ValidHuaweiCacheBackupID(c.ID) && cacheBackupMarker.MatchString(c.Marker)
}

func ValidHuaweiCacheBackupID(id string) bool {
	return huaweiCacheBackupID.MatchString(id)
}

type CacheBackupCreator interface {
	PrepareCacheBackup(context.Context, Scope, CacheBackupCreate) (func(context.Context) (string, error), error)
	ObserveCacheBackup(context.Context, Scope, CacheBackupCreate, time.Time, string) (ActionResult, string, error)
}
