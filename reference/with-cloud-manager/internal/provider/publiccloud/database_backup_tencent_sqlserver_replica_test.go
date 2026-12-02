package publiccloud

import (
	"slices"
	"testing"
	"time"

	"with-cloud-manager/internal/provider"
)

func TestTencentSQLServerBackupReplicaEvidence(t *testing.T) {
	start := time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC)
	query := databaseBackupQuery{region: "ap-guangzhou", start: start, end: start.Add(time.Hour), zone: time.UTC}
	row := sqlServerBackup{Id: 202691, Strategy: new(0), Status: new(1), BackupFormat: "pkg", Region: query.region,
		StartTime: start.Format(time.DateTime), EndTime: start.Add(time.Minute).Format(time.DateTime)}
	row.CrossBackupStatus = []sqlServerBackupReplica{
		{CrossRegion: "ap-shanghai", CrossStatus: new(1)},
		{CrossRegion: "ap-beijing", CrossStatus: new(0)},
		{CrossRegion: "ap-chongqing", CrossStatus: new(4)},
		{CrossRegion: "ap-nanjing", CrossStatus: new(2)},
		{CrossRegion: "ap-hongkong"},
		{CrossRegion: "ap-singapore", CrossStatus: new(99)},
	}
	want := []provider.DatabaseBackupReplica{
		{Region: "ap-beijing", Status: "pending"},
		{Region: "ap-chongqing", Status: "syncing"},
		{Region: "ap-hongkong", Status: "unknown"},
		{Region: "ap-nanjing", Status: "failed"},
		{Region: "ap-shanghai", Status: "ready"},
		{Region: "ap-singapore", Status: "unknown"},
	}
	got, err := row.project(query)
	if err != nil || !got.RecoveryEligible || !slices.Equal(got.Replicas, want) {
		t.Fatalf("unexpected replica projection: %+v %v", got, err)
	}
	for _, tc := range []struct {
		name     string
		replicas []sqlServerBackupReplica
	}{
		{"duplicate", []sqlServerBackupReplica{row.CrossBackupStatus[0], row.CrossBackupStatus[0]}},
		{"source region", []sqlServerBackupReplica{{CrossRegion: query.region, CrossStatus: new(1)}}},
		{"invalid region", []sqlServerBackupReplica{{CrossRegion: "invalid region", CrossStatus: new(1)}}},
		{"size cap", make([]sqlServerBackupReplica, provider.MaxDatabaseBackupReplicas+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := row
			row.CrossBackupStatus = tc.replicas
			got, err := row.project(query)
			if err != nil || !got.RecoveryEligible || len(got.Replicas) != 0 {
				t.Fatalf("invalid replica list affected known local backup evidence: %+v %v", got, err)
			}
		})
	}
	row.Region = ""
	got, err = row.project(query)
	if err != nil || len(got.Replicas) != 0 {
		t.Fatalf("unscoped replica evidence: %+v %v", got, err)
	}
}
