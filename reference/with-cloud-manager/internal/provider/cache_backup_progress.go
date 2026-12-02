package provider

import (
	"context"
	"time"
)

const CacheBackupCheckpointLifetime = 15 * time.Minute

type CacheBackupProgress struct {
	Jobs    map[string]CacheBackupJobCheckpoint
	SaveJob func(context.Context, string, CacheBackupJobCheckpoint) error
}

type CacheBackupJobCheckpoint struct {
	ObservedAt time.Time
	Files      []CacheBackupFileCheckpoint
}

type CacheBackupFileCheckpoint struct {
	ID        string    `json:"id"`
	NodeID    string    `json:"node_id"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
}

func (c CacheBackupJobCheckpoint) ValidUntil() time.Time {
	until := c.ObservedAt.Add(CacheBackupCheckpointLifetime)
	for _, file := range c.Files {
		if !file.ExpiresAt.IsZero() && file.ExpiresAt.Before(until) {
			until = file.ExpiresAt
		}
	}
	return until
}
