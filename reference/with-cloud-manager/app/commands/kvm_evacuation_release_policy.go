package commands

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/kvm"
)

type evacuationReleasePolicy struct {
	Version           int       `json:"version"`
	Tenant            string    `json:"tenant"`
	Project           string    `json:"project"`
	Site              string    `json:"site"`
	APIBase           string    `json:"api_base"`
	APIRevision       string    `json:"api_revision"`
	ReviewerPublicKey string    `json:"reviewer_public_key"`
	From              time.Time `json:"from"`
	Until             time.Time `json:"until"`
	VM                string    `json:"vm_id"`
	Migration         string    `json:"migration_id"`
	SourceHost        string    `json:"source_host"`
	SourceUUID        string    `json:"source_uuid"`
	TargetHost        string    `json:"target_host"`
	TargetUUID        string    `json:"target_uuid"`
	BMCSystemUUID     string    `json:"bmc_system_uuid"`
	FenceGeneration   int64     `json:"source_fence_generation"`
	Networks          []string  `json:"isolated_networks"`
	IPv4              string    `json:"ipv4"`
	Image             string    `json:"image_id"`
	ImageSHA256       string    `json:"image_sha256"`
	GuestSHA256       string    `json:"guest_checkpoint_sha256"`
	MaxRPOMillis      *int64    `json:"max_rpo_ms"`
	MaxRTOMillis      int64     `json:"max_rto_ms"`
}

func readEvacuationPolicy(raw []byte, base *url.URL, tenant, project string) (evacuationReleasePolicy, ed25519.PublicKey, error) {
	var p evacuationReleasePolicy
	invalid := errors.New("invalid KVM evacuation release policy or scope")
	if !models.DecodeUniqueJSONObject(raw, &p, true) || p.Version != 1 || p.Tenant != tenant || p.Project != project ||
		!releaseIdentifier(p.Site) || !releaseIdentifier(p.Migration) || !releaseIdentifier(p.SourceHost) ||
		!releaseIdentifier(p.TargetHost) || p.SourceHost == p.TargetHost || p.SourceUUID == p.TargetUUID ||
		p.FenceGeneration < 2 || kvm.IPv4MAC(p.IPv4) == "" || !releaseIdentifier(p.Image) ||
		!validReleaseHex(p.ImageSHA256, sha256.Size) || !validReleaseHex(p.GuestSHA256, sha256.Size) ||
		!models.ValidBuildRevision(p.APIRevision) || p.From.IsZero() || !p.From.Before(p.Until) || p.Until.After(time.Now()) ||
		p.MaxRPOMillis == nil || *p.MaxRPOMillis < 0 || p.MaxRTOMillis < 1 || len(p.Networks) == 0 || len(p.Networks) > 32 {
		return p, nil, invalid
	}
	for _, id := range []string{p.VM, p.SourceUUID, p.TargetUUID, p.BMCSystemUUID} {
		if !validVerificationUUID(id) || id == "00000000-0000-0000-0000-000000000000" {
			return p, nil, invalid
		}
	}
	seen := make(map[string]bool, len(p.Networks))
	for _, network := range p.Networks {
		if !releaseIdentifier(network) || seen[network] {
			return p, nil, invalid
		}
		seen[network] = true
	}
	origin, err := projecthttp.BaseURL(p.APIBase)
	key, keyErr := hex.DecodeString(p.ReviewerPublicKey)
	if err != nil || strings.TrimSuffix(origin.String(), "/") != strings.TrimSuffix(base.String(), "/") ||
		keyErr != nil || len(key) != ed25519.PublicKeySize {
		return p, nil, invalid
	}
	return p, ed25519.PublicKey(key), nil
}

type signedEvacuationEvidence struct {
	Version              int             `json:"version"`
	PolicySHA256         string          `json:"policy_sha256"`
	ConfirmationRevision int64           `json:"fence_revision"`
	RunningRevision      int64           `json:"running_revision"`
	CheckpointAt         time.Time       `json:"checkpoint_at"`
	FailedAt             time.Time       `json:"failure_at"`
	RestoredAt           time.Time       `json:"restored_at"`
	CheckpointRecord     releaseArtifact `json:"checkpoint_record"`
	FailureRecord        releaseArtifact `json:"failure_record"`
	Isolation            releaseArtifact `json:"isolation"`
	RequestEvidence      releaseArtifact `json:"request_evidence"`
	RestoredData         releaseArtifact `json:"restored_data"`
	Cleanup              releaseArtifact `json:"source_cleanup"`
	Rollback             releaseArtifact `json:"rollback"`
}

func (e signedEvacuationEvidence) matches(p evacuationReleasePolicy, policyHash string) bool {
	return e.Version == 1 && e.PolicySHA256 == policyHash && e.ConfirmationRevision >= 2 && e.RunningRevision > 1 &&
		hostFenceObservedBetween(e.CheckpointAt, p.From, e.FailedAt) && e.FailedAt.Before(e.RestoredAt) &&
		!e.RestoredAt.After(p.Until) && e.RestoredData.SHA256 == p.GuestSHA256
}
