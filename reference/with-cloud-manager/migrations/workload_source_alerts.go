package migrations

import _ "embed"

//go:embed sql/workload_source_alerts.sql
var workloadSourceAlertsSQL string

func WorkloadSourceAlerts() string { return workloadSourceAlertsSQL }
