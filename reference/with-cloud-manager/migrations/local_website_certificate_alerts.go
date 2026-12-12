package migrations

import _ "embed"

//go:embed sql/local_website_certificate_alerts.sql
var localWebsiteCertificateAlertsSQL string

func LocalWebsiteCertificateAlerts() string { return localWebsiteCertificateAlertsSQL }
