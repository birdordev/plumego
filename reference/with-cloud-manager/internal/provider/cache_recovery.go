package provider

import (
	"context"
	"regexp"
	"time"
)

type CacheRecoveryPlacement struct {
	VPC           string `json:"vpc_id"`
	Subnet        string `json:"subnet_id"`
	SecurityGroup string `json:"security_group_id"`
	Zone          string `json:"zone"`
}

type CacheRecovery struct {
	SourceID            string                     `json:"source_id"`
	BackupID            string                     `json:"backup_id"`
	BackupOperationID   string                     `json:"backup_operation_id,omitempty"`
	ClassicBackup       *ClassicCacheRecoveryBatch `json:"-"`
	Name                string                     `json:"name"`
	DestinationID       string                     `json:"destination_id,omitempty"`
	DestinationRevision int64                      `json:"destination_revision,omitempty"`
	DestinationMode     string                     `json:"destination_mode,omitempty"`
	ProxyMultiDB        bool                       `json:"proxy_multi_db,omitempty"`
	CacheRecoveryPlacement
}

const HuaweiCacheCluster = "cluster"
const HuaweiCacheProxy = "proxy"

const AlibabaClassicCacheCluster = "Machine/cluster"
const AlibabaClassicCacheBackupRetention = 7 * 24 * time.Hour

type ClassicCacheRecoveryBatch struct {
	DispatchedAt time.Time
	CompletedAt  time.Time
	Jobs         []string
	Files        []string
}

func (batch ClassicCacheRecoveryBatch) Valid() bool {
	return !batch.DispatchedAt.IsZero() && !batch.CompletedAt.Before(batch.DispatchedAt) &&
		len(batch.Files) >= 2 && len(batch.Files) <= MaxAlibabaCacheBackupJobs &&
		len(batch.Jobs) <= len(batch.Files) && ValidAlibabaCacheBackupJobs(batch.Jobs) && ValidAlibabaCacheBackupFiles(batch.Files)
}

var cacheBackupOperationID = regexp.MustCompile(`^[A-Z2-7]{26}$`)

var tencentCacheRecoveryName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{3,58}$`)

func (spec CacheRecovery) ValidFor(vendor string) bool {
	if !ValidCacheBackupSource(vendor, spec.SourceID) {
		return false
	}
	if spec.BackupOperationID != "" {
		if vendor != AlibabaECS || spec.BackupID != "" || !cacheBackupOperationID.MatchString(spec.BackupOperationID) {
			return false
		}
	} else if !ValidCacheBackupID(vendor, spec.BackupID) {
		return false
	}
	if vendor == HuaweiECS {
		return spec.SourceID != spec.DestinationID && ValidCacheBackupSource(vendor, spec.DestinationID) &&
			spec.DestinationRevision > 0 && tencentCacheRecoveryName.MatchString(spec.Name) && spec.ValidHuawei() &&
			ValidHuaweiCacheRecoveryMode(spec.DestinationMode) && (!spec.ProxyMultiDB || spec.DestinationMode == HuaweiCacheProxy)
	}
	if spec.DestinationID != "" || spec.DestinationRevision != 0 || spec.DestinationMode != "" || spec.ProxyMultiDB {
		return false
	}
	switch vendor {
	case TencentCVM:
		return tencentCacheRecoveryName.MatchString(spec.Name) && spec.ValidTencent()
	case AlibabaECS:
		return recoveryNameWithoutDot.MatchString(spec.Name) && spec.ValidAlibaba()
	default:
		return false
	}
}

func ValidHuaweiCacheRecoveryMode(mode string) bool {
	return mode == "" || mode == HuaweiCacheCluster || mode == HuaweiCacheProxy
}

func (p CacheRecoveryPlacement) ValidTencent() bool {
	return recoveryVPCID.MatchString(p.VPC) && tencentRecoverySubnet.MatchString(p.Subnet) &&
		tencentRecoveryGroup.MatchString(p.SecurityGroup) && recoveryCode.MatchString(p.Zone)
}

func (p CacheRecoveryPlacement) ValidAlibaba() bool {
	return recoveryVPCID.MatchString(p.VPC) && alibabaRecoverySubnet.MatchString(p.Subnet) &&
		p.SecurityGroup == "" && recoveryCode.MatchString(p.Zone)
}

func (p CacheRecoveryPlacement) ValidHuawei() bool {
	return recoveryUUID.MatchString(p.VPC) && recoveryUUID.MatchString(p.Subnet) &&
		p.SecurityGroup == "" && recoveryCode.MatchString(p.Zone)
}

func CacheRecoveryProduct(vendor string) string {
	switch vendor {
	case TencentCVM:
		return TencentRedis
	case AlibabaECS:
		return AlibabaTair
	case HuaweiECS:
		return HuaweiDCS
	default:
		return ""
	}
}

type CacheRecoverer interface {
	PrepareCacheRecovery(context.Context, Scope, CacheRecovery, string) (func(context.Context) (LaunchReceipt, error), error)
	ObserveCacheRecovery(context.Context, Scope, CacheRecovery, string, LaunchReceipt) (Object, error)
}
