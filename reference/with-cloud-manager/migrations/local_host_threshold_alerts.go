package migrations

import _ "embed"

//go:embed sql/local_host_threshold_alerts.sql
var localHostThresholdAlertsSQL string

func LocalHostThresholdAlerts() string { return localHostThresholdAlertsSQL }
