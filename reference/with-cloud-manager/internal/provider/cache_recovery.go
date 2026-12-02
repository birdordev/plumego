package provider

import (
	"context"
	"regexp"
)

type CacheRecoveryPlacement struct {
	VPC           string `json:"vpc_id"`
	Subnet        string `json:"subnet_id"`
	SecurityGroup string `json:"security_group_id"`
	Zone          string `json:"zone"`
}

type CacheRecovery struct {
	SourceID            string `json:"source_id"`
	BackupID            string `json:"backup_id"`
	Name                string `json:"name"`
	DestinationID       string `json:"destination_id,omitempty"`
	DestinationRevision int64  `json:"destination_revision,omitempty"`
	CacheRecoveryPlacement
}

var tencentCacheRecoveryName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{3,58}$`)

func (spec CacheRecovery) ValidFor(vendor string) bool {
	if !ValidCacheBackupSource(vendor, spec.SourceID) || !ValidCacheBackupID(vendor, spec.BackupID) {
		return false
	}
	if vendor == HuaweiECS {
		return spec.SourceID != spec.DestinationID && ValidCacheBackupSource(vendor, spec.DestinationID) &&
			spec.DestinationRevision > 0 && tencentCacheRecoveryName.MatchString(spec.Name) && spec.ValidHuawei()
	}
	if spec.DestinationID != "" || spec.DestinationRevision != 0 {
		return false
	}
	switch vendor {
	case TencentCVM:
		return tencentCacheRecoveryName.MatchString(spec.Name) && spec.ValidTencent()
	case AlibabaECS:
		return alibabaRecoveryName.MatchString(spec.Name) && spec.ValidAlibaba()
	default:
		return false
	}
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
