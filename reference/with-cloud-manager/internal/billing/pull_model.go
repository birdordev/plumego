package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/provider"
)

var ErrPullProfile = errors.New("billing pull profile generation conflicts with the active configuration")
var ErrPullLease = errors.New("billing pull lease expired or was replaced")
var ErrPullRelease = errors.New("billing pull could not release its canceled lease")
var ErrPullAccountBusy = errors.New("another billing pull is active for this account")

const (
	MinPullInterval             = 60
	MaxPullInterval             = 86400
	PullCompletionMigration     = "0218_billing_pull_completion"
	PullAccountLeaseMigration   = "0230_billing_pull_account_lease"
	PullCooldownMigration       = "0231_billing_pull_cooldown"
	PullArchiveProfileMigration = "0232_billing_pull_archive_profile"
	pullTimeout                 = 60 * time.Second
	pullLease                   = 90 * time.Second
)

type PullJob struct {
	Key
	Generation         int64        `json:"generation"`
	IntervalSeconds    int          `json:"interval_seconds"`
	Region             string       `json:"region"`
	Bucket             string       `json:"bucket"`
	Manifest           Manifest     `json:"manifest"`
	Objects            []PullObject `json:"objects"`
	CompletionManifest string       `json:"completion_manifest,omitempty"`
}

type PullReader interface {
	Head(context.Context, string, string) (provider.ObjectMeta, error)
	Read(context.Context, string, provider.ObjectMeta, int64) ([]byte, error)
}

type Puller struct {
	store   Store
	job     PullJob
	id      string
	digest  string
	profile []byte
	reader  PullReader
}

type PullStatus struct {
	Outcome        string     `json:"outcome"`
	Generation     int64      `json:"generation"`
	Observation    string     `json:"observation_sha256,omitempty"`
	ReportRevision *int64     `json:"report_revision,omitempty"`
	NextAt         time.Time  `json:"next_at"`
	AttemptedAt    *time.Time `json:"attempted_at,omitempty"`
	Failures       int        `json:"failures"`
}

type PullAccountCooldown struct{ RetryAt time.Time }

func (e *PullAccountCooldown) Error() string {
	return "billing account is cooling down until " + e.RetryAt.UTC().Format(time.RFC3339Nano)
}

func MigratePulls(ctx context.Context, db *sql.DB) error {
	for _, version := range []string{"0096_billing_pull", ReadBudgetMigration, dbschema.CloudReadBudgetMigration,
		PullCompletionMigration, PullAccountLeaseMigration, PullCooldownMigration, PullArchiveProfileMigration} {
		if err := dbschema.Apply(ctx, db, version); err != nil {
			return err
		}
	}
	return nil
}

func pullJobID(key Key) string {
	return digestOf([]byte(strings.Join([]string{key.Tenant, key.Project, key.Account, key.Period, key.Source}, "\x00")))
}

func NewPuller(store Store, job PullJob, reader PullReader) (Puller, error) {
	if !job.Valid() || job.Generation < 1 || job.IntervalSeconds < MinPullInterval || job.IntervalSeconds > MaxPullInterval ||
		!validID(job.Region) || !validID(job.Bucket) || reader == nil || len(job.Objects) < 1 || len(job.Objects) > MaxParts ||
		job.Manifest.validate(job.Source) != nil || job.CompletionManifest != "" && !provider.ValidObjectKey(job.CompletionManifest) {
		return Puller{}, ErrInvalid
	}
	objects := slices.Clone(job.Objects)
	slices.SortFunc(objects, func(a, b PullObject) int { return strings.Compare(a.Key, b.Key) })
	var parts int
	for i := range objects {
		object := &objects[i]
		if !object.valid() || object.Key == job.CompletionManifest || i > 0 && objects[i-1].Key == object.Key {
			return Puller{}, ErrInvalid
		}
		object.Entries = slices.Clone(object.Entries)
		slices.Sort(object.Entries)
		parts += max(1, len(object.Entries))
	}
	if parts > MaxParts {
		return Puller{}, ErrInvalid
	}
	job.Objects = objects
	encoded, err := json.Marshal(job)
	if err != nil || len(encoded) > 128<<10 {
		return Puller{}, ErrInvalid
	}
	// Separate configuration from the signing credential; the schedule table records only a
	// digest of non-sensitive configuration.
	if err := json.Unmarshal(encoded, &job); err != nil {
		return Puller{}, ErrInvalid
	}
	return Puller{store: store, job: job, id: pullJobID(job.Key), digest: digestOf(encoded), profile: encoded, reader: reader}, nil
}
