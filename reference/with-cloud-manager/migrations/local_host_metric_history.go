package migrations

import _ "embed"

//go:embed sql/local_host_metric_history.sql
var localHostMetricHistorySQL string

func LocalHostMetricHistory() string { return localHostMetricHistorySQL }
