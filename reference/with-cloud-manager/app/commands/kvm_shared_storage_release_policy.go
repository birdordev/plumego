package commands

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/kvm"
)

type sharedStorageReleaseHost struct {
	Host       string `json:"host"`
	UUID       string `json:"host_uuid"`
	Generation int64  `json:"generation"`
	LocalPool  string `json:"local_pool"`
	Mount      string `json:"mount"`
}

type sharedStorageReleasePolicy struct {
	Version             int                        `json:"version"`
	Tenant              string                     `json:"tenant"`
	Project             string                     `json:"project"`
	Site                string                     `json:"site"`
	Trial               string                     `json:"trial_id"`
	APIBase             string                     `json:"api_base"`
	APIRevision         string                     `json:"api_revision"`
	ReviewerPublicKey   string                     `json:"reviewer_public_key"`
	From                time.Time                  `json:"from"`
	Until               time.Time                  `json:"until"`
	Pool                kvm.SharedStorageSpec      `json:"pool"`
	Hosts               []sharedStorageReleaseHost `json:"hosts"`
	DataSHA256          string                     `json:"data_sha256"`
	WitnessDiskMiB      int64                      `json:"witness_disk_mib"`
	MaxWithdrawalMillis int64                      `json:"max_withdrawal_ms"`
	MaxRecoveryMillis   int64                      `json:"max_recovery_ms"`
}

func readSharedStorageReleasePolicy(raw []byte, base *url.URL, tenant, project string) (sharedStorageReleasePolicy, ed25519.PublicKey, error) {
	var p sharedStorageReleasePolicy
	invalid := errors.New("invalid KVM shared storage policy or scope")
	if !models.DecodeUniqueJSONObject(raw, &p, true) || p.Version != 1 || p.Tenant != tenant || p.Project != project ||
		!releaseIdentifier(p.Site) || !releaseIdentifier(p.Trial) || !models.ValidBuildRevision(p.APIRevision) ||
		p.From.IsZero() || !p.From.Before(p.Until) || p.Until.After(time.Now()) ||
		!p.Pool.Valid() || len(p.Hosts) != 2 || p.Hosts[0].Host == p.Hosts[1].Host || p.Hosts[0].UUID == p.Hosts[1].UUID ||
		!validReleaseHex(p.DataSHA256, sha256.Size) || p.WitnessDiskMiB < 1 || p.WitnessDiskMiB > p.Pool.CapacityMiB ||
		p.MaxWithdrawalMillis < 1 || p.MaxRecoveryMillis < 1 {
		return p, nil, invalid
	}
	for _, h := range p.Hosts {
		if !releaseIdentifier(h.Host) || !releaseIdentifier(h.LocalPool) || !validVerificationUUID(h.UUID) ||
			h.UUID == "00000000-0000-0000-0000-000000000000" || h.Generation < 1 ||
			!path.IsAbs(h.Mount) || h.Mount == "/" || path.Clean(h.Mount) != h.Mount || len(h.Mount) > 1024 ||
			strings.IndexFunc(h.Mount, unicode.IsControl) >= 0 {
			return p, nil, invalid
		}
	}
	origin, err := projecthttp.BaseURL(p.APIBase)
	key, keyErr := hex.DecodeString(p.ReviewerPublicKey)
	if err != nil || strings.TrimSuffix(origin.String(), "/") != strings.TrimSuffix(base.String(), "/") ||
		keyErr != nil || len(key) != ed25519.PublicKeySize {
		return p, nil, invalid
	}
	return p, ed25519.PublicKey(key), nil
}

type signedSharedStorageRelease struct {
	Version      int             `json:"version"`
	PolicySHA256 string          `json:"policy_sha256"`
	Trace        releaseArtifact `json:"trace"`
	Rollback     releaseArtifact `json:"rollback"`
}
