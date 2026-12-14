package migrations

import _ "embed"

//go:embed sql/pod_namespace_threshold_alerts.sql
var podNamespaceThresholdAlertsSQL string

func PodNamespaceThresholdAlerts() string { return podNamespaceThresholdAlertsSQL }
