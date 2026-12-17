package localruntime

import (
	"context"
	"database/sql"
	"time"

	"with-cloud-manager/internal/dbschema"
)

const ProtectionDiagnosticsMigration = "0487_local_protection_diagnostics"

func MigrateProtectionDiagnostics(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, ProtectionDiagnosticsMigration)
}

// 记录中心首次看到状态的时间。采样间隔内已经结束的中间状态不能从当前回执推断。
func protectionDiagnostics(name string, previous, current *ProtectionObservation, at time.Time) []observedDiagnostic {
	var events []observedDiagnostic
	if previous == nil {
		previous = &ProtectionObservation{}
	}
	if current.Status != previous.Status || current.Receipt != nil && (previous.Receipt == nil ||
		!current.Receipt.Current.StartedAt.Equal(previous.Receipt.Current.StartedAt)) {
		events = append(events, observedDiagnostic{at, "protection", name, "", "schedule_status", current.Status})
	}
	audit, old := current.Audit, previous.Audit
	if audit == nil {
		if old != nil {
			events = append(events, observedDiagnostic{at, "protection", name, "", "audit_removed", ""})
		}
	} else if old == nil || old.State != audit.State || !old.CheckedAt.Equal(audit.CheckedAt) {
		events = append(events, observedDiagnostic{at, "protection", name, "", "repository_check", audit.State})
	}
	return events
}
