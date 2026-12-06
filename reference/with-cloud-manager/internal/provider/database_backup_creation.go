package provider

import (
	"context"
	"regexp"
	"strconv"
	"time"
)

var huaweiManualBackupID = regexp.MustCompile(`^[a-f0-9]{32}br[0-9]{2}$`)
var alibabaDatabaseBackupSource = regexp.MustCompile(`^(rm|pgm)-[a-z0-9]{1,124}$`)
var tencentPostgresBackupSource = regexp.MustCompile(`^postgres-[a-z0-9]{1,119}$`)
var tencentSQLServerBackupSource = regexp.MustCompile(`^mssql-[a-z0-9]{1,122}$`)
var tencentPostgresBackupID = regexp.MustCompile(`^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$`)
var databaseBackupMarker = regexp.MustCompile(`^cmp-rds-[A-Z2-7]{26}$`)

type DatabaseBackupCreate struct {
	ID, Engine, Marker string
}

type DatabaseBackupReceipt struct {
	RequestID, JobID, BackupID, Method string
}

func SupportsDatabaseBackupCreation(vendor, id string, database DatabaseDetails) bool {
	product := databaseBackupProduct(vendor, id)
	return product != "" && database.Product == product && ValidDatabaseBackupTarget(vendor, id, database)
}

func databaseBackupProduct(vendor, id string) string {
	switch {
	case vendor == HuaweiECS && ValidDatabaseRecoveryInstanceID(vendor, "mysql", id):
		return HuaweiRDS
	case vendor == AlibabaECS && alibabaDatabaseBackupSource.MatchString(id):
		return AlibabaRDS
	case vendor == TencentCVM && ValidDatabaseRecoveryInstanceID(vendor, "mysql", id):
		return TencentCDB
	case vendor == TencentCVM && tencentPostgresBackupSource.MatchString(id):
		return TencentPostgreSQL
	case vendor == TencentCVM && tencentSQLServerBackupSource.MatchString(id):
		return TencentSQLServer
	default:
		return ""
	}
}

func DatabaseBackupAPIVersion(vendor, engine, id string) string {
	product := databaseBackupProduct(vendor, id)
	if product == "" || !ValidDatabaseBackupTarget(vendor, id, DatabaseDetails{Product: product, Engine: engine}) {
		return ""
	}
	return databaseAPIVersion(product)
}

func databaseAPIVersion(product string) string {
	switch product {
	case HuaweiRDS:
		return "v3"
	case AlibabaRDS:
		return "2014-08-15"
	case TencentCDB:
		return "2017-03-20"
	case TencentPostgreSQL:
		return "2017-03-12"
	case TencentSQLServer:
		return "2018-03-28"
	default:
		return ""
	}
}

func ValidDatabaseBackupSource(id string) bool {
	return databaseBackupProduct(HuaweiECS, id) != "" || databaseBackupProduct(AlibabaECS, id) != "" ||
		databaseBackupProduct(TencentCVM, id) != ""
}

func (target DatabaseBackupCreate) ValidFor(vendor string) bool {
	return databaseBackupMarker.MatchString(target.Marker) &&
		SupportsDatabaseBackupCreation(vendor, target.ID, DatabaseDetails{Product: databaseBackupProduct(vendor, target.ID), Engine: target.Engine})
}

func ValidManualDatabaseBackupID(vendor, id string) bool {
	switch vendor {
	case HuaweiECS:
		return huaweiManualBackupID.MatchString(id)
	case AlibabaECS:
		return validDatabaseBackupNumber(id)
	case TencentCVM:
		return validDatabaseBackupNumber(id) || tencentPostgresBackupID.MatchString(id)
	default:
		return false
	}
}

func validDatabaseBackupNumber(id string) bool {
	n, err := strconv.ParseUint(id, 10, 64)
	return err == nil && n != 0 && strconv.FormatUint(n, 10) == id
}

func (receipt DatabaseBackupReceipt) ValidFor(vendor, engine string) bool {
	switch vendor {
	case HuaweiECS:
		return receipt.JobID == "" && receipt.Method == "" && receipt.BackupID == "" &&
			(receipt.RequestID == "" || ValidManualDatabaseBackupID(vendor, receipt.RequestID))
	case AlibabaECS:
		methodValid := receipt.Method == "Snapshot" || (engine != "mariadb" && receipt.Method == "Physical")
		return receipt.RequestID != "" && receipt.BackupID == "" && validDatabaseBackupNumber(receipt.JobID) &&
			methodValid
	case TencentCVM:
		if receipt.RequestID == "" {
			return false
		}
		switch engine {
		case "mysql":
			return validDatabaseBackupNumber(receipt.JobID) && receipt.BackupID == "" &&
				(receipt.Method == "Logical" || receipt.Method == "Snapshot")
		case "postgresql":
			return receipt.JobID == "" && tencentPostgresBackupID.MatchString(receipt.BackupID) && receipt.Method == "Physical"
		case "sqlserver":
			return validDatabaseBackupNumber(receipt.JobID) && receipt.BackupID == "" && receipt.Method == "Instance"
		}
		return false
	default:
		return false
	}
}

func (receipt DatabaseBackupReceipt) Matches(vendor, engine, id string) bool {
	if !receipt.ValidFor(vendor, engine) || !ValidManualDatabaseBackupID(vendor, id) {
		return false
	}
	switch vendor {
	case HuaweiECS:
		return receipt.RequestID == "" || id == receipt.RequestID
	case TencentCVM:
		if engine == "postgresql" {
			return id == receipt.BackupID
		}
		return validDatabaseBackupNumber(id)
	default:
		return true
	}
}

type DatabaseBackupCreator interface {
	PrepareDatabaseBackup(context.Context, Scope, DatabaseBackupCreate) (func(context.Context) (DatabaseBackupReceipt, error), error)
	ObserveDatabaseBackup(context.Context, Scope, DatabaseBackupCreate, time.Time, DatabaseBackupReceipt) (ActionResult, string, error)
}
