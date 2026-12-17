package migrations

import _ "embed"

//go:embed sql/local_workspace_upload_usage.sql
var localWorkspaceUploadUsageSQL string

func LocalWorkspaceUploadUsage() string { return localWorkspaceUploadUsageSQL }
