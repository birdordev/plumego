package migrations

import _ "embed"

//go:embed sql/local_recovery_ledger.sql
var localRecoveryLedgerSQL string

func LocalRecoveryLedger() string { return localRecoveryLedgerSQL }

//go:embed sql/local_project_protection.sql
var localProjectProtectionSQL string

func LocalProjectProtection() string { return localProjectProtectionSQL }
