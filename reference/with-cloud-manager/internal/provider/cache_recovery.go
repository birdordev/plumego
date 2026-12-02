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
	SourceID string `json:"source_id"`
	BackupID string `json:"backup_id"`
	Name     string `json:"name"`
	CacheRecoveryPlacement
}

var tencentCacheRecoveryName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{3,58}$`)

func (spec CacheRecovery) ValidFor(vendor string) bool {
	return vendor == TencentCVM && ValidCacheBackupSource(vendor, spec.SourceID) && ValidCacheBackupID(vendor, spec.BackupID) &&
		tencentCacheRecoveryName.MatchString(spec.Name) && spec.ValidTencent()
}

func (p CacheRecoveryPlacement) ValidTencent() bool {
	return recoveryVPCID.MatchString(p.VPC) && tencentRecoverySubnet.MatchString(p.Subnet) &&
		tencentRecoveryGroup.MatchString(p.SecurityGroup) && recoveryCode.MatchString(p.Zone)
}

type CacheRecoverer interface {
	PrepareCacheRecovery(context.Context, Scope, CacheRecovery, string) (func(context.Context) (LaunchReceipt, error), error)
	ObserveCacheRecovery(context.Context, Scope, CacheRecovery, string, LaunchReceipt) (Object, error)
}
