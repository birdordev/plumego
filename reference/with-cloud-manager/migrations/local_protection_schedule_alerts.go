package migrations

import _ "embed"

//go:embed sql/local_protection_schedule_alerts.sql
var localProtectionScheduleAlertsSQL string

func LocalProtectionScheduleAlerts() string { return localProtectionScheduleAlertsSQL }
