package provider

import (
	"context"
	"regexp"
	"time"
)

var huaweiManualBackupID = regexp.MustCompile(`^[a-f0-9]{32}br[0-9]{2}$`)
var databaseBackupMarker = regexp.MustCompile(`^cmp-rds-[A-Z2-7]{26}$`)

type DatabaseBackupCreate struct {
	ID, Engine, Marker string
}

func SupportsDatabaseBackupCreation(vendor, id string, database DatabaseDetails) bool {
	return vendor == HuaweiECS && ValidDatabaseRecoveryInstanceID(vendor, id) && database.Product == HuaweiRDS &&
		(database.Engine == "mysql" || database.Engine == "postgresql")
}

func (target DatabaseBackupCreate) ValidFor(vendor string) bool {
	return databaseBackupMarker.MatchString(target.Marker) &&
		SupportsDatabaseBackupCreation(vendor, target.ID, DatabaseDetails{Product: HuaweiRDS, Engine: target.Engine})
}

func ValidManualDatabaseBackupID(vendor, id string) bool {
	return vendor == HuaweiECS && huaweiManualBackupID.MatchString(id)
}

type DatabaseBackupCreator interface {
	PrepareDatabaseBackup(context.Context, Scope, DatabaseBackupCreate) (func(context.Context) (string, error), error)
	ObserveDatabaseBackup(context.Context, Scope, DatabaseBackupCreate, time.Time, string) (ActionResult, string, error)
}
