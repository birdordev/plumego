package delivery

import (
	"context"
	"errors"
	"strings"
	"time"
)

type SiteDiagnostic struct {
	Application string    `json:"application"`
	Version     string    `json:"version"`
	CheckedAt   time.Time `json:"checked_at"`
	Health      Health    `json:"health"`
	Database    string    `json:"database,omitempty"`
}

// DiagnoseSite returns bounded evidence and never invokes mutation commands.
func DiagnoseSite(ctx context.Context, bundlePath, databaseProfile string) (SiteDiagnostic, error) {
	bundle, err := ReadComposeBundle(bundlePath)
	if err != nil {
		return SiteDiagnostic{}, err
	}
	report := SiteDiagnostic{Application: bundle.Application.Name, Version: bundle.Application.Version, CheckedAt: time.Now().UTC()}
	report.Health, err = CheckHealth(ctx, bundle)
	if databaseProfile == "" {
		return report, err
	}
	db, profileErr := loadSiteDatabase(databaseProfile)
	if profileErr != nil || db.bundle.SHA256 != bundle.SHA256 || db.bundle.Target != bundle.Target {
		return report, errors.Join(err, errors.New("database profile does not match the diagnosed site"))
	}
	id, dbErr := db.container(ctx)
	report.Database = "unavailable"
	if dbErr == nil {
		value, queryErr := db.psql(ctx, id, "--no-align", "--tuples-only", "--command", "SELECT 1").Output()
		if queryErr == nil && strings.TrimSpace(string(value)) == "1" {
			report.Database = "ready"
			return report, err
		}
	}
	return report, errors.Join(err, errors.New("site database health check failed"))
}
