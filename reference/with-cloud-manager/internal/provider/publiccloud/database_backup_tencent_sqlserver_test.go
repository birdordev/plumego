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

func TestTencentSQLServerFileRecoveryEvidence(t *testing.T) {
	start := time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC)
	query := databaseBackupQuery{region: "ap-guangzhou", start: start, end: start.Add(time.Hour), zone: time.UTC}
	group := sqlServerBackup{GroupId: "241259", Strategy: new(1), Status: new(1), BackupFormat: "single",
		Region: query.region, StartTime: start.Format(time.DateTime), EndTime: start.Add(time.Minute).Format(time.DateTime)}
	result, err := group.project(query)
	if err != nil || !result.FileRecoveryEligible || result.RecoveryEligible || result.ID != "group-241259" {
		t.Fatalf("valid file group did not qualify as a distinct source: %+v %v", result, err)
	}
	for _, tt := range []struct {
		name  string
		alter func(*sqlServerBackup)
	}{
		{"missing region", func(row *sqlServerBackup) { row.Region = "" }},
		{"pending group", func(row *sqlServerBackup) { row.Status = new(0) }},
		{"mixed IDs", func(row *sqlServerBackup) { row.Id = 9007199254740993 }},
		{"missing grouping evidence", func(row *sqlServerBackup) { row.Strategy = nil }},
		{"missing finish time", func(row *sqlServerBackup) { row.EndTime = "" }},
		{"outside collection window", func(row *sqlServerBackup) { row.EndTime = query.end.Add(time.Second).Format(time.DateTime) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			row := group
			tt.alter(&row)
			result, err := row.project(query)
			if err != nil || result.FileRecoveryEligible || result.RecoveryEligible {
				t.Fatalf("group gained recovery eligibility without evidence: %+v %v", result, err)
			}
		})
	}
	group.Region = "ap-shanghai"
	if _, err := group.project(query); !provider.IsFailure(err, provider.InvalidResponse) {
		t.Fatalf("wrong-region group was accepted: %v", err)
	}
}
