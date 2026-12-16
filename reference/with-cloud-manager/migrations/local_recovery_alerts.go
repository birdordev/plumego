package migrations

import _ "embed"

//go:embed sql/local_recovery_alerts.sql
var localRecoveryAlertsSQL string

func LocalRecoveryAlerts() string { return localRecoveryAlertsSQL }

//go:embed sql/local_recovery_latest.sql
var localRecoveryLatestSQL string

func LocalRecoveryLatest() string { return localRecoveryLatestSQL }
