package provider

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"time"
)

type DatabaseRecoveryPlacement struct {
	VPC           string `json:"vpc_id"`
	Subnet        string `json:"subnet_id"`
	SecurityGroup string `json:"security_group_id"`
	Zone          string `json:"zone"`
	Flavor        string `json:"flavor"`
	StorageType   string `json:"storage_type"`
	StorageGiB    int    `json:"storage_gib"`
	CPU           int    `json:"cpu,omitempty"`
	MemoryMiB     int    `json:"memory_mib,omitempty"`
}

type DatabaseRecovery struct {
	SourceID            string                `json:"source_id"`
	Name                string                `json:"name"`
	RestoreTime         time.Time             `json:"restore_time,omitzero"`
	BackupID            string                `json:"backup_id,omitempty"`
	BackupFileID        string                `json:"backup_file_id,omitempty"`
	Engine              string                `json:"engine,omitempty"`
	DestinationID       string                `json:"destination_id,omitempty"`
	DestinationRegion   string                `json:"destination_region,omitempty"`
	DestinationRevision int64                 `json:"destination_revision,omitempty"`
	DatabaseNames       DatabaseRecoveryNames `json:"database_names,omitempty"`
	DatabaseRecoveryPlacement
}

func (spec DatabaseRecovery) Equal(other DatabaseRecovery) bool {
	return spec.SourceID == other.SourceID && spec.Name == other.Name &&
		spec.RestoreTime.Equal(other.RestoreTime) && spec.BackupID == other.BackupID && spec.BackupFileID == other.BackupFileID &&
		spec.Engine == other.Engine && spec.DestinationID == other.DestinationID &&
		spec.DestinationRegion == other.DestinationRegion &&
		spec.DestinationRevision == other.DestinationRevision &&
		spec.DatabaseRecoveryPlacement == other.DatabaseRecoveryPlacement &&
		slices.Equal(spec.DatabaseNames, other.DatabaseNames)
}

type DatabaseRecoverer interface {
	PrepareDatabaseRecovery(context.Context, Scope, DatabaseRecovery, string) (func(context.Context) (LaunchReceipt, error), error)
	ObserveDatabaseRecovery(context.Context, Scope, DatabaseRecovery, string, LaunchReceipt) (Object, error)
}

var recoveryName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{3,63}$`)
var recoveryUUID = regexp.MustCompile(`^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$`)
var recoveryCode = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,95}$`)
var huaweiRecoveryInstanceID = regexp.MustCompile(`^[a-f0-9]{32}in[0-9]{2}$`)
var alibabaPostgresRecoveryID = regexp.MustCompile(`^pgm-[a-z0-9]{1,123}$`)
var alibabaRecoveryInstanceID = regexp.MustCompile(`^rm-[a-z0-9]{1,124}$`)
var recoveryNameWithoutDot = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{3,63}$`)
var recoveryVPCID = regexp.MustCompile(`^vpc-[a-z0-9]{1,123}$`)
var alibabaRecoverySubnet = regexp.MustCompile(`^vsw-[a-z0-9]{1,123}$`)
var tencentRecoveryInstanceID = regexp.MustCompile(`^cdb-[a-z0-9]{1,123}$`)
var tencentRecoverySubnet = regexp.MustCompile(`^subnet-[a-z0-9]{1,120}$`)
var tencentRecoveryGroup = regexp.MustCompile(`^sg-[a-z0-9]{1,124}$`)

func ValidDatabaseRecoveryInstanceID(vendor, engine, id string) bool {
	switch vendor {
	case HuaweiECS:
		return huaweiRecoveryInstanceID.MatchString(id)
	case AlibabaECS:
		if engine == "postgresql" {
			return alibabaPostgresRecoveryID.MatchString(id)
		}
		return (engine == "mysql" || engine == "sqlserver") && alibabaRecoveryInstanceID.MatchString(id)
	case TencentCVM:
		if engine == "sqlserver" {
			return tencentSQLServerBackupSource.MatchString(id)
		}
		if engine == "postgresql" {
			return tencentPostgresBackupSource.MatchString(id)
		}
		return engine == "mysql" && tencentRecoveryInstanceID.MatchString(id)
	default:
		return false
	}
}

func (placement DatabaseRecoveryPlacement) ValidFor(vendor string) bool {
	return placement.ValidForEngine(vendor, "mysql")
}

func (placement DatabaseRecoveryPlacement) ValidForEngine(vendor, engine string) bool {
	if !supportsDatabaseRecoveryEngine(vendor, engine) {
		return false
	}
	if !recoveryCode.MatchString(placement.Zone) || !recoveryCode.MatchString(placement.Flavor) {
		return false
	}
	if vendor != TencentCVM && (placement.CPU != 0 || placement.MemoryMiB != 0) {
		return false
	}
	switch vendor {
	case HuaweiECS:
		minimum, maximum, diskType := 20, 10000, "CLOUDSSD"
		switch engine {
		case "postgresql":
			minimum, maximum = 40, 4000
		case "sqlserver":
			minimum, diskType = 40, "ULTRAHIGH"
		}
		return recoveryUUID.MatchString(placement.VPC) && recoveryUUID.MatchString(placement.Subnet) &&
			recoveryUUID.MatchString(placement.SecurityGroup) && placement.StorageType == diskType &&
			placement.StorageGiB >= minimum && placement.StorageGiB <= maximum && placement.StorageGiB%10 == 0
	case AlibabaECS:
		return recoveryVPCID.MatchString(placement.VPC) && alibabaRecoverySubnet.MatchString(placement.Subnet) &&
			placement.SecurityGroup == "" && validAlibabaRecoveryStorage(engine, placement.StorageType) &&
			placement.StorageGiB >= 20 && placement.StorageGiB <= 64000 && placement.StorageGiB%5 == 0
	case TencentCVM:
		if engine == "sqlserver" {
			return false
		}
		if !recoveryVPCID.MatchString(placement.VPC) || !tencentRecoverySubnet.MatchString(placement.Subnet) ||
			!tencentRecoveryGroup.MatchString(placement.SecurityGroup) || placement.CPU < 1 || placement.CPU > 256 ||
			placement.MemoryMiB < 1 || placement.MemoryMiB > 4*1024*1024 || placement.StorageGiB < 1 || placement.StorageGiB > 64000 {
			return false
		}
		if engine == "postgresql" {
			switch placement.StorageType {
			case "PHYSICAL_LOCAL_SSD", "CLOUD_PREMIUM", "CLOUD_SSD", "CLOUD_HSSD":
				return placement.MemoryMiB%1024 == 0 && placement.StorageGiB%10 == 0
			default:
				return false
			}
		}
		return (placement.Flavor == "UNIVERSAL" || placement.Flavor == "EXCLUSIVE") && placement.StorageType == "local_ssd"
	default:
		return false
	}
}

func validAlibabaRecoveryStorage(engine, storage string) bool {
	if storage == "cloud_essd" {
		return true
	}
	return (engine == "postgresql" || engine == "sqlserver") && (storage == "cloud_essd2" || storage == "cloud_essd3" || storage == "general_essd")
}

func (spec DatabaseRecovery) ValidFor(vendor string) bool {
	at := spec.RestoreTime.UTC()
	placement := spec.DatabaseRecoveryPlacement
	if spec.DestinationRegion != "" && (vendor != TencentCVM || spec.RecoveryEngine() != "sqlserver" ||
		len(spec.DestinationRegion) > 63 || !databaseBackupReplicaRegion.MatchString(spec.DestinationRegion)) {
		return false
	}
	if spec.DatabaseNames != nil &&
		(vendor != TencentCVM || spec.RecoveryEngine() != "sqlserver" || !spec.DatabaseNames.valid()) {
		return false
	}
	if spec.BackupFileID != "" && (vendor != TencentCVM || spec.RecoveryEngine() != "sqlserver" || !spec.validBackupFile()) {
		return false
	}
	if spec.DestinationID != "" || spec.DestinationRevision != 0 || (vendor == TencentCVM && spec.RecoveryEngine() == "sqlserver") {
		fromBackup := at.IsZero() && (spec.BackupFileID != "" || ValidDatabaseRecoveryBackupID(vendor, "sqlserver", spec.BackupID))
		fromPoint := spec.BackupID == "" && at.Year() >= 1970 && at.Year() <= 9999 && at.Nanosecond() == 0
		return vendor == TencentCVM && spec.RecoveryEngine() == "sqlserver" &&
			ValidDatabaseRecoveryInstanceID(vendor, "sqlserver", spec.SourceID) &&
			spec.DestinationID != spec.SourceID && ValidDatabaseRecoveryInstanceID(vendor, "sqlserver", spec.DestinationID) &&
			spec.DestinationRevision > 0 && spec.Name == "" && placement == (DatabaseRecoveryPlacement{}) &&
			(fromBackup || fromPoint)
	}
	if !ValidDatabaseRecoveryInstanceID(vendor, spec.RecoveryEngine(), spec.SourceID) || !placement.ValidForEngine(vendor, spec.RecoveryEngine()) {
		return false
	}
	if spec.BackupID != "" {
		if !at.IsZero() || !ValidDatabaseRecoveryBackupID(vendor, spec.RecoveryEngine(), spec.BackupID) {
			return false
		}
	} else if at.Year() < 1970 || at.Year() > 9999 {
		return false
	}
	if vendor == AlibabaECS {
		if spec.RecoveryEngine() == "sqlserver" && spec.BackupID == "" {
			return false
		}
		return recoveryNameWithoutDot.MatchString(spec.Name) && at.Nanosecond() == 0
	}
	if vendor == TencentCVM {
		if spec.RecoveryEngine() == "postgresql" {
			return len(spec.Name) < 60 && recoveryNameWithoutDot.MatchString(spec.Name) && at.Nanosecond() == 0
		}
		return len(spec.Name) <= 60 && recoveryName.MatchString(spec.Name) && at.Nanosecond() == 0
	}
	name := recoveryName
	if spec.RecoveryEngine() != "mysql" {
		name = recoveryNameWithoutDot
	}
	return name.MatchString(spec.Name) && at.Nanosecond()%int(time.Millisecond) == 0
}

func (spec DatabaseRecovery) TargetRegion(sourceRegion string) string {
	if spec.DestinationRegion != "" {
		return spec.DestinationRegion
	}
	return sourceRegion
}

func DatabaseRecoveryAPIVersion(vendor, engine, id string) string {
	if !ValidDatabaseRecoveryInstanceID(vendor, engine, id) {
		return ""
	}
	return databaseAPIVersion(databaseBackupProduct(vendor, id))
}

func ValidDatabaseRecoveryBackupID(vendor, engine, id string) bool {
	switch vendor {
	case HuaweiECS:
		return ValidManualDatabaseBackupID(vendor, id) || recoveryUUID.MatchString(id)
	case TencentCVM:
		if engine == "postgresql" {
			return recoveryUUID.MatchString(id)
		}
		if engine == "sqlserver" {
			n, err := strconv.ParseInt(id, 10, 64)
			return err == nil && n > 0 && strconv.FormatInt(n, 10) == id
		}
		return engine == "mysql" && validDatabaseBackupNumber(id)
	case AlibabaECS:
		return validDatabaseBackupNumber(id)
	default:
		return false
	}
}

func (spec DatabaseRecovery) RecoveryEngine() string {
	if spec.Engine == "" {
		return "mysql"
	}
	return spec.Engine
}

func supportsDatabaseRecoveryEngine(vendor, engine string) bool {
	switch vendor {
	case HuaweiECS, AlibabaECS, TencentCVM:
		return engine == "mysql" || engine == "postgresql" || engine == "sqlserver"
	default:
		return false
	}
}

func SupportsDatabaseRecovery(vendor string, db DatabaseDetails) bool {
	return supportsDatabaseRecoveryEngine(vendor, db.Engine) &&
		((vendor == HuaweiECS && db.Product == HuaweiRDS) ||
			(vendor == AlibabaECS && db.Product == AlibabaRDS) ||
			(vendor == TencentCVM && ((db.Product == TencentCDB && db.Engine == "mysql") ||
				(db.Product == TencentPostgreSQL && db.Engine == "postgresql") ||
				(db.Product == TencentSQLServer && db.Engine == "sqlserver"))))
}

func (window DatabaseRestoreWindow) Contains(at time.Time) bool {
	return !at.Before(window.Start) && !at.After(window.End)
}
