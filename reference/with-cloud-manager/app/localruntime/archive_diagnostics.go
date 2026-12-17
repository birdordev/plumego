package localruntime

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"with-cloud-manager/internal/dbschema"
)

const ArchiveDiagnosticsMigration = "0488_local_archive_diagnostics"

func MigrateArchiveDiagnostics(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, ArchiveDiagnosticsMigration)
}

func validArchiveResource(id string) bool {
	kind, name, ok := strings.Cut(id, "/")
	return ok && (kind == mysqlArchiveKind || kind == postgresWALKind) && protectionScheduleName.MatchString(name)
}

// 只投影采集端观测。由中心时钟判定的超时和恢复保留在独立告警事件中。
func archiveSample(item Resource) (string, time.Time) {
	if sample := item.MySQLArchive; sample != nil {
		if sample.Report == nil {
			return sample.Status, time.Time{}
		}
		r := sample.Report
		if r.Health == "healthy" {
			return r.State, r.CheckedAt
		}
		return r.Health, r.CheckedAt
	}
	if sample := item.PostgresWAL; sample != nil {
		if sample.Report == nil {
			return sample.Status, time.Time{}
		}
		return sample.Report.State, sample.Report.CheckedAt
	}
	return "", time.Time{}
}

func archiveDiagnostic(previous, current Resource, at time.Time) (observedDiagnostic, bool) {
	prior, last := archiveSample(previous)
	state, checked := archiveSample(current)
	code := "archive_status"
	switch {
	case !checked.IsZero() && checked.Before(last):
		code = "archive_older_sample"
	case state == prior:
		return observedDiagnostic{}, false
	}
	return observedDiagnostic{at, "archive", current.Name, current.Kind, code, state}, true
}
