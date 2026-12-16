package migrations

import _ "embed"

//go:embed sql/local_postgres_wal_alerts.sql
var localPostgresWALAlertsSQL string

func LocalPostgresWALAlerts() string { return localPostgresWALAlertsSQL }
