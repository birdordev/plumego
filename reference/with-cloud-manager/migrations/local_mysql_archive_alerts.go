package migrations

import _ "embed"

//go:embed sql/local_mysql_archive_alerts.sql
var localMySQLArchiveAlertsSQL string

func LocalMySQLArchiveAlerts() string { return localMySQLArchiveAlertsSQL }
