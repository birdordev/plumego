package publiccloud

import (
	"math"
	"testing"
	"time"

	"with-cloud-manager/internal/provider"
)

func TestTencentSQLServerBackupRecoveryEvidence(t *testing.T) {
	start := time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC)
	const region = "ap-guangzhou"
	query := databaseBackupQuery{region: region, start: start, end: start.Add(time.Hour), zone: time.UTC}
	whole, partial := 0, 1
	ready, pending := 1, 0
	base := sqlServerBackup{Id: 9007199254740993, Strategy: &whole, Status: &ready, BackupFormat: "pkg",
		Region: region, StartTime: start.Format(time.DateTime), EndTime: start.Add(time.Minute).Format(time.DateTime)}

	result, err := base.project(query)
	if err != nil || !result.RecoveryEligible || result.ID != "9007199254740993" {
		t.Fatalf("whole-instance package evidence was not projected: %+v %v", result, err)
	}
	for _, tt := range []struct {
		name  string
		alter func(*sqlServerBackup)
	}{
		{"missing strategy", func(row *sqlServerBackup) { row.Strategy = nil }},
		{"partial package", func(row *sqlServerBackup) { row.Strategy = &partial }},
		{"whole instance with per-database files", func(row *sqlServerBackup) { row.BackupFormat = "single" }},
		{"package with group ID", func(row *sqlServerBackup) { row.GroupId = "group-id" }},
		{"missing region", func(row *sqlServerBackup) { row.Region = "" }},
		{"outside native ID range", func(row *sqlServerBackup) { row.Id = math.MaxInt64 + 1 }},
		{"pending", func(row *sqlServerBackup) { row.Status = &pending }},
		{"missing finish time", func(row *sqlServerBackup) { row.EndTime = "" }},
		{"future finish time", func(row *sqlServerBackup) { row.EndTime = query.end.Add(time.Second).Format(time.DateTime) }},
		{"outside start window", func(row *sqlServerBackup) { row.StartTime = query.start.Add(-time.Second).Format(time.DateTime) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			row := base
			tt.alter(&row)
			result, err := row.project(query)
			if err != nil || result.RecoveryEligible {
				t.Fatalf("backup metadata should be visible without recovery eligibility: %+v %v", result, err)
			}
		})
	}

	base.Region = "ap-shanghai"
	if _, err := base.project(query); !provider.IsFailure(err, provider.InvalidResponse) {
		t.Fatalf("wrong-region response was accepted: %v", err)
	}
}
