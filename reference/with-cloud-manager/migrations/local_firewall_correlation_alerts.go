package migrations

import _ "embed"

//go:embed sql/local_firewall_correlation_alerts.sql
var localFirewallCorrelationAlertsSQL string

func LocalFirewallCorrelationAlerts() string { return localFirewallCorrelationAlertsSQL }
