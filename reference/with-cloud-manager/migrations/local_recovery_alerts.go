package migrations

import _ "embed"

//go:embed sql/local_recovery_alerts.sql
var localRecoveryAlertsSQL string

func LocalRecoveryAlerts() string { return localRecoveryAlertsSQL }

//go:embed sql/local_recovery_latest.sql
var localRecoveryLatestSQL string

func LocalRecoveryLatest() string { return localRecoveryLatestSQL }

//go:embed sql/local_recovery_pending.sql
var localRecoveryPendingSQL string

func LocalRecoveryPending() string { return localRecoveryPendingSQL }

//go:embed sql/local_recovery_overdue.sql
var localRecoveryOverdueSQL string

func LocalRecoveryOverdue() string { return localRecoveryOverdueSQL }
