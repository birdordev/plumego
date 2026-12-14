package migrations

import _ "embed"

//go:embed sql/container_group_threshold_alerts.sql
var containerGroupThresholdAlertsSQL string

func ContainerGroupThresholdAlerts() string { return containerGroupThresholdAlertsSQL }
