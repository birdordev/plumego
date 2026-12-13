package migrations

import _ "embed"

//go:embed sql/local_diagnostic_timeline.sql
var localDiagnosticTimelineSQL string

func LocalDiagnosticTimeline() string { return localDiagnosticTimelineSQL }
