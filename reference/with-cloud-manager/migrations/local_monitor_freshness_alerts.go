package migrations

import _ "embed"

//go:embed sql/local_monitor_freshness_alerts.sql
var localMonitorFreshnessAlertsSQL string

func LocalMonitorFreshnessAlerts() string { return localMonitorFreshnessAlertsSQL }
