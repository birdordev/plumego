package migrations

import _ "embed"

//go:embed sql/local_workspace_operation_history.sql
var localWorkspaceOperationHistorySQL string

func LocalWorkspaceOperationHistory() string { return localWorkspaceOperationHistorySQL }
