package migrations

import _ "embed"

//go:embed sql/local_recovery_ledger.sql
var localRecoveryLedgerSQL string

func LocalRecoveryLedger() string { return localRecoveryLedgerSQL }
