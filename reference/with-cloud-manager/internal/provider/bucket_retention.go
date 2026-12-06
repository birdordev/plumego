package provider

import "context"

const (
	BucketRetentionUnconfigured = "unconfigured"
	BucketRetentionObjectLock   = "object_lock"
	BucketRetentionInProgress   = "bucket_in_progress"
	BucketRetentionLocked       = "bucket_locked"
)

const BucketRetentionProtected FailureKind = "bucket_retention_protected"

type BucketRetention struct {
	State  string `json:"state"`
	Period int    `json:"period,omitempty"`
	Unit   string `json:"unit,omitempty"`
}

func (r BucketRetention) Valid() bool {
	switch r.State {
	case BucketRetentionUnconfigured:
		return r.Period == 0 && r.Unit == ""
	case BucketRetentionObjectLock:
		switch r.Unit {
		case "":
			return r.Period == 0
		case "days":
			return r.Period >= 1 && r.Period <= 36500
		case "years":
			return r.Period >= 1 && r.Period <= 100
		}
	case BucketRetentionInProgress, BucketRetentionLocked:
		return r.Unit == "days" && r.Period >= 1 && r.Period <= 25550
	}
	return false
}

type BucketRetentionReader interface {
	ReadBucketRetention(context.Context, Scope, string, string) (BucketRetention, error)
}
