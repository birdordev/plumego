package provider

import (
	"regexp"
	"strings"
)

var tencentSQLServerBackupGroup = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,122}$`)

func TencentSQLServerBackupGroupID(backupID string) string {
	id, exists := strings.CutPrefix(backupID, "group-")
	if !exists || !tencentSQLServerBackupGroup.MatchString(id) {
		return ""
	}
	return id
}

func (spec DatabaseRecovery) validBackupFile() bool {
	return spec.RestoreTime.IsZero() && TencentSQLServerBackupGroupID(spec.BackupID) != "" &&
		ValidDatabaseRecoveryBackupID(TencentCVM, "sqlserver", spec.BackupFileID) && len(spec.DatabaseNames) == 1
}
