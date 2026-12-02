package provider

import (
	"context"
	"regexp"
	"strconv"
	"time"
)

var huaweiManualBackupID = regexp.MustCompile(`^[a-f0-9]{32}br[0-9]{2}$`)
var alibabaDatabaseBackupSource = regexp.MustCompile(`^(rm|pgm)-[a-z0-9]{1,124}$`)
var databaseBackupMarker = regexp.MustCompile(`^cmp-rds-[A-Z2-7]{26}$`)

type DatabaseBackupCreate struct {
	ID, Engine, Marker string
}

type DatabaseBackupReceipt struct {
	RequestID, JobID, Method string
}

func SupportsDatabaseBackupCreation(vendor, id string, database DatabaseDetails) bool {
	return (database.Engine == "mysql" || database.Engine == "postgresql") &&
		((vendor == HuaweiECS && database.Product == HuaweiRDS && ValidDatabaseRecoveryInstanceID(vendor, id)) ||
			(vendor == AlibabaECS && database.Product == AlibabaRDS && alibabaDatabaseBackupSource.MatchString(id)))
}

func ValidDatabaseBackupSource(id string) bool {
	return ValidDatabaseRecoveryInstanceID(HuaweiECS, id) || alibabaDatabaseBackupSource.MatchString(id)
}

func (target DatabaseBackupCreate) ValidFor(vendor string) bool {
	product := HuaweiRDS
	if vendor == AlibabaECS {
		product = AlibabaRDS
	}
	return databaseBackupMarker.MatchString(target.Marker) &&
		SupportsDatabaseBackupCreation(vendor, target.ID, DatabaseDetails{Product: product, Engine: target.Engine})
}

func ValidManualDatabaseBackupID(vendor, id string) bool {
	return (vendor == HuaweiECS && huaweiManualBackupID.MatchString(id)) || (vendor == AlibabaECS && validAlibabaDatabaseBackupNumber(id))
}

func validAlibabaDatabaseBackupNumber(id string) bool {
	n, err := strconv.ParseUint(id, 10, 64)
	return err == nil && n != 0 && strconv.FormatUint(n, 10) == id
}

func (receipt DatabaseBackupReceipt) ValidFor(vendor string) bool {
	switch vendor {
	case HuaweiECS:
		return receipt.JobID == "" && receipt.Method == "" &&
			(receipt.RequestID == "" || ValidManualDatabaseBackupID(vendor, receipt.RequestID))
	case AlibabaECS:
		return receipt.RequestID != "" && validAlibabaDatabaseBackupNumber(receipt.JobID) &&
			(receipt.Method == "Physical" || receipt.Method == "Snapshot")
	default:
		return false
	}
}

type DatabaseBackupCreator interface {
	PrepareDatabaseBackup(context.Context, Scope, DatabaseBackupCreate) (func(context.Context) (DatabaseBackupReceipt, error), error)
	ObserveDatabaseBackup(context.Context, Scope, DatabaseBackupCreate, time.Time, DatabaseBackupReceipt) (ActionResult, string, error)
}
