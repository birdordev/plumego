package provider

import (
	"cmp"
	"regexp"
	"slices"
)

const MaxDatabaseBackupReplicas = 16

type DatabaseBackupReplica struct {
	Region string `json:"region"`
	Status string `json:"status"`
}

var databaseBackupReplicaRegion = regexp.MustCompile(`^[a-z][a-z0-9]*(?:-[a-z0-9]+){1,6}$`)

func NormalizeDatabaseBackupReplicas(replicas []DatabaseBackupReplica) error {
	if len(replicas) > MaxDatabaseBackupReplicas {
		return &Failure{Kind: InvalidResponse}
	}
	for _, replica := range replicas {
		if len(replica.Region) > 63 || !databaseBackupReplicaRegion.MatchString(replica.Region) ||
			!slices.Contains([]string{"pending", "syncing", "ready", "failed", "unknown"}, replica.Status) {
			return &Failure{Kind: InvalidResponse}
		}
	}
	slices.SortFunc(replicas, func(a, b DatabaseBackupReplica) int { return cmp.Compare(a.Region, b.Region) })
	for i := 1; i < len(replicas); i++ {
		if replicas[i-1].Region == replicas[i].Region {
			return &Failure{Kind: InvalidResponse}
		}
	}
	return nil
}
