package provider

import "context"

const MaxBucketLifecycleRules = 1000

const (
	BucketLifecycleUnconfigured = "unconfigured"
	BucketLifecycleInactive     = "inactive"
	BucketLifecycleActive       = "active"
)

// BucketLifecycle summarizes configured rules. A rule can contribute to multiple action counts.
type BucketLifecycle struct {
	Status                  string `json:"status"`
	EnabledRules            int    `json:"enabled_rules"`
	DisabledRules           int    `json:"disabled_rules"`
	CurrentExpirationRules  int    `json:"current_expiration_rules"`
	PreviousExpirationRules int    `json:"previous_expiration_rules"`
	DeleteMarkerRules       int    `json:"delete_marker_rules"`
	TransitionRules         int    `json:"transition_rules"`
	MultipartCleanupRules   int    `json:"multipart_cleanup_rules"`
}

func (s BucketLifecycle) Valid() bool {
	if s.EnabledRules < 0 || s.EnabledRules > MaxBucketLifecycleRules ||
		s.DisabledRules < 0 || s.DisabledRules > MaxBucketLifecycleRules-s.EnabledRules {
		return false
	}
	for _, count := range [...]int{s.CurrentExpirationRules, s.PreviousExpirationRules, s.DeleteMarkerRules, s.TransitionRules, s.MultipartCleanupRules} {
		if count < 0 || count > s.EnabledRules {
			return false
		}
	}
	switch s.Status {
	case BucketLifecycleUnconfigured:
		return s.EnabledRules == 0 && s.DisabledRules == 0
	case BucketLifecycleInactive:
		return s.EnabledRules == 0 && s.DisabledRules > 0
	case BucketLifecycleActive:
		return s.EnabledRules > 0
	default:
		return false
	}
}

type BucketLifecycleReader interface {
	ReadBucketLifecycle(context.Context, Scope, string, string) (BucketLifecycle, error)
}
