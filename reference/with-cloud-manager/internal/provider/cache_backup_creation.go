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
	case AlibabaECS:
		return len(id) > len("r-") && strings.HasPrefix(id, "r-") && cacheAssetID.MatchString(id)
	default:
		return false
	}
}

func CacheBackupProduct(vendor string) string {
	switch vendor {
	case HuaweiECS:
		return HuaweiDCS
	case TencentCVM:
		return TencentRedis
	case AlibabaECS:
		return AlibabaTair
	default:
		return ""
	}
}

func CacheBackupAPIVersion(vendor, id string) string {
	if !ValidCacheBackupSource(vendor, id) {
		return ""
	}
	switch vendor {
	case HuaweiECS:
		return "v2"
	case TencentCVM:
		return "2018-04-12"
	case AlibabaECS:
		return "2015-01-01"
	default:
		return ""
	}
}

func ValidCacheBackupID(vendor, id string) bool {
	switch vendor {
	case HuaweiECS:
		return huaweiCacheBackupID.MatchString(id)
	case TencentCVM:
		return cacheAssetID.MatchString(id)
	case AlibabaECS:
		return ValidAlibabaCacheBackupNumber(id) || (len(id) > len("cb-") && strings.HasPrefix(id, "cb-") && cacheAssetID.MatchString(id))
	default:
		return false
	}
}

func TencentCacheBackupTaskID(receipt string) (int64, bool) {
	id, err := strconv.ParseInt(receipt, 10, 64)
	return id, err == nil && id > 0 && strconv.FormatInt(id, 10) == receipt
}

type CacheBackupCreator interface {
	PrepareCacheBackup(context.Context, Scope, CacheBackupCreate) (func(context.Context) (CacheBackupReceipt, error), error)
	ObserveCacheBackup(context.Context, Scope, CacheBackupCreate, time.Time, CacheBackupReceipt, CacheBackupProgress) (ActionResult, CacheBackupEvidence, error)
}

type CacheBackupReceipt struct {
	RequestID string
	JobIDs    []string
	Variant   string
}

type CacheBackupEvidence struct {
	BackupID   string
	FileIDs    []string
	ValidUntil time.Time
}

const MaxAlibabaCacheBackupJobs = 256

func ValidAlibabaCacheBackupNumber(value string) bool {
	id, err := strconv.ParseUint(value, 10, 64)
	return err == nil && id > 0 && strconv.FormatUint(id, 10) == value
}

func ValidAlibabaCacheBackupJobs(jobs []string) bool {
	return validAlibabaCacheBackupNumbers(jobs, MaxAlibabaCacheBackupJobs)
}

func ValidAlibabaCacheBackupFiles(files []string) bool {
	return validAlibabaCacheBackupNumbers(files, MaxCacheBackups)
}

func validAlibabaCacheBackupNumbers(values []string, limit int) bool {
	if len(values) == 0 || len(values) > limit {
		return false
	}
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		if _, duplicate := seen[value]; duplicate || !ValidAlibabaCacheBackupNumber(value) {
			return false
		}
		seen[value] = struct{}{}
	}
	return true
}
