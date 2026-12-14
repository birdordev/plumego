package migrations

import _ "embed"

//go:embed sql/website_traffic_source_alerts.sql
var websiteTrafficSourceAlertsSQL string

func WebsiteTrafficSourceAlerts() string { return websiteTrafficSourceAlertsSQL }
