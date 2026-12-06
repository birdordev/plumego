package operations

import (
	"time"

	"with-cloud-manager/internal/provider"
)

const ManagedBackupEvidenceVersion = 1
const CacheBackupEvidenceTimeout = 5 * time.Minute

type ManagedBackupEvidenceReport struct {
	Version            int                           `json:"version"`
	Tenant             string                        `json:"tenant"`
	Project            string                        `json:"project"`
	Operation          string                        `json:"operation_id"`
	Provider           string                        `json:"provider"`
	ProviderAPIVersion string                        `json:"provider_api_version"`
	Account            string                        `json:"account"`
	Region             string                        `json:"region"`
	AssetID            string                        `json:"asset_id"`
	DatabaseBackup     *DatabaseBackupEvidenceIntent `json:"database_backup,omitempty"`
	CacheBackup        *CacheBackupEvidenceIntent    `json:"cache_backup,omitempty"`
	ReadbackExpiresAt  time.Time                     `json:"readback_expires_at,omitzero"`
	BackupFingerprint  string                        `json:"backup_fingerprint,omitempty"`
	Lifecycle          OperationEvidenceLifecycle    `json:"lifecycle"`
	BuildRevision      string                        `json:"build_revision"`
	StartedAt          time.Time                     `json:"started_at"`
	CheckedAt          time.Time                     `json:"checked_at"`
	Failure            provider.FailureKind          `json:"failure,omitempty"`
	Passed             bool                          `json:"passed"`
}
