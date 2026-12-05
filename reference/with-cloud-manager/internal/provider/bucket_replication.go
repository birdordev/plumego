package provider

import "context"

// BucketReplication describes the rules reported by the source bucket.
type BucketReplication string

const (
	BucketReplicationUnconfigured  BucketReplication = "unconfigured"
	BucketReplicationInactive      BucketReplication = "inactive"
	BucketReplicationActive        BucketReplication = "active"
	BucketReplicationTransitioning BucketReplication = "transitioning"
)

func (s BucketReplication) Valid() bool {
	switch s {
	case BucketReplicationUnconfigured, BucketReplicationInactive, BucketReplicationActive, BucketReplicationTransitioning:
		return true
	}
	return false
}

type BucketReplicationReader interface {
	ReadBucketReplication(context.Context, Scope, string, string) (BucketReplication, error)
}
