package commands

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"math"
	"net/url"
	"strings"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
)

type hostFenceTarget struct {
	Site     string `json:"site"`
	Host     string `json:"host"`
	HostUUID string `json:"host_uuid"`
}

type hostFenceReleasePolicy struct {
	hostFenceTarget
	Version           int       `json:"version"`
	Tenant            string    `json:"tenant"`
	Project           string    `json:"project"`
	APIBase           string    `json:"api_base"`
	APIRevision       string    `json:"api_revision"`
	ReviewerPublicKey string    `json:"reviewer_public_key"`
	From              time.Time `json:"from"`
	Until             time.Time `json:"until"`
	FenceGeneration   int64     `json:"fence_generation"`
	OldAgent          string    `json:"old_agent"`
	ReplacementAgent  string    `json:"replacement_agent"`
	BMCSystemUUID     string    `json:"bmc_system_uuid"`
	Networks          []string  `json:"isolated_networks"`
}

type signedHostFenceFiles struct {
	Version        int             `json:"version"`
	PolicySHA256   string          `json:"policy_sha256"`
	FenceRevision  int64           `json:"fence_revision"`
	RejoinRevision int64           `json:"rejoin_revision"`
	Isolation      releaseArtifact `json:"isolation"`
	Rejoin         releaseArtifact `json:"rejoin"`
	Agents         releaseArtifact `json:"agent_transition"`
	Rollback       releaseArtifact `json:"rollback"`
}

func readHostFenceReleasePolicy(raw []byte, base *url.URL, tenant, project string) (hostFenceReleasePolicy, ed25519.PublicKey, error) {
	var p hostFenceReleasePolicy
	invalid := errors.New("invalid KVM host fence release policy or scope")
	if !models.DecodeUniqueJSONObject(raw, &p, true) || p.Version != 1 || p.Tenant != tenant || p.Project != project ||
		!releaseIdentifier(p.Site) || !releaseIdentifier(p.Host) || !validVerificationUUID(p.HostUUID) ||
		!validVerificationUUID(p.BMCSystemUUID) || p.HostUUID == "00000000-0000-0000-0000-000000000000" ||
		p.BMCSystemUUID == "00000000-0000-0000-0000-000000000000" || p.FenceGeneration < 2 || p.FenceGeneration == math.MaxInt64 ||
		!releaseIdentifier(p.OldAgent) || !releaseIdentifier(p.ReplacementAgent) || p.OldAgent == p.ReplacementAgent ||
		!models.ValidBuildRevision(p.APIRevision) || p.From.IsZero() || !p.From.Before(p.Until) || p.Until.After(time.Now()) ||
		len(p.Networks) == 0 || len(p.Networks) > 32 {
		return p, nil, invalid
	}
	origin, err := projecthttp.BaseURL(p.APIBase)
	key, keyErr := hex.DecodeString(p.ReviewerPublicKey)
	if err != nil || strings.TrimSuffix(origin.String(), "/") != strings.TrimSuffix(base.String(), "/") ||
		keyErr != nil || len(key) != ed25519.PublicKeySize {
		return p, nil, invalid
	}
	networks := make(map[string]bool, len(p.Networks))
	for _, id := range p.Networks {
		if !releaseIdentifier(id) || networks[id] {
			return p, nil, invalid
		}
		networks[id] = true
	}
	return p, ed25519.PublicKey(key), nil
}

func (f signedHostFenceFiles) matches(rawHash string) bool {
	return f.Version == 1 && f.PolicySHA256 == rawHash && f.FenceRevision >= 2 &&
		f.RejoinRevision >= f.FenceRevision && f.RejoinRevision-f.FenceRevision >= 2
}

func (p hostFenceReleasePolicy) matchesLifecycle(events fenceEvidenceReport, f signedHostFenceFiles) bool {
	return events.hasApprovedLifecycle() && events.Confirmation.Generation == p.FenceGeneration &&
		events.RejoinRequest.ReplacementAgent == p.ReplacementAgent &&
		events.Confirmation.EvidenceSHA256 == f.Isolation.SHA256 && events.RejoinRequest.EvidenceSHA256 == f.Rejoin.SHA256 &&
		!events.Request.OccurredAt.Before(p.From) && events.Request.OccurredAt.Before(events.Confirmation.OccurredAt) &&
		events.Confirmation.OccurredAt.Before(events.RejoinRequest.OccurredAt) &&
		events.RejoinRequest.OccurredAt.Before(events.RejoinApproval.OccurredAt) &&
		!events.RejoinApproval.OccurredAt.After(p.Until)
}
