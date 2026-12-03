package commands

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

const maxReclaimDisks = 128
const maxReclaimNetworks = 16

type reclaimReleaseTarget struct {
	Account  string `json:"account"`
	Site     string `json:"site"`
	SystemID string `json:"system_id"`
	Reclaim  string `json:"reclaim_id"`
}

type reclaimReleaseDisk struct {
	ID     string `json:"id"`
	Method string `json:"method"`
}

type reclaimReleasePolicy struct {
	reclaimReleaseTarget
	Version           int                  `json:"version"`
	Tenant            string               `json:"tenant"`
	Project           string               `json:"project"`
	OwnershipRevision int64                `json:"ownership_revision"`
	TargetProject     string               `json:"target_project,omitempty"`
	Recovery          string               `json:"recovery_id,omitempty"`
	APIBase           string               `json:"api_base"`
	APIRevision       string               `json:"api_revision"`
	ReviewerPublicKey string               `json:"reviewer_public_key"`
	From              time.Time            `json:"from"`
	Until             time.Time            `json:"until"`
	Disks             []reclaimReleaseDisk `json:"disks"`
	Networks          []string             `json:"isolated_networks"`
}

func readReclaimReleasePolicy(raw []byte, base *url.URL, tenant, project string) (reclaimReleasePolicy, ed25519.PublicKey, error) {
	var p reclaimReleasePolicy
	invalid := errors.New("invalid bare-metal reclaim release policy or scope")
	if !models.DecodeUniqueJSONObject(raw, &p, true) || p.Version != 1 || p.Tenant != tenant || p.Project != project ||
		!releaseIdentifier(p.Account) || !releaseIdentifier(p.Site) || !releaseIdentifier(p.Reclaim) ||
		!validVerificationUUID(p.SystemID) || p.SystemID == "00000000-0000-0000-0000-000000000000" || p.OwnershipRevision < 1 ||
		(p.TargetProject != "" && (!releaseIdentifier(p.TargetProject) || p.TargetProject == project)) ||
		(p.Recovery != "" && !releaseIdentifier(p.Recovery)) || !models.ValidBuildRevision(p.APIRevision) ||
		p.From.IsZero() || !p.From.Before(p.Until) || p.Until.After(time.Now()) ||
		len(p.Disks) == 0 || len(p.Disks) > maxReclaimDisks || len(p.Networks) == 0 || len(p.Networks) > maxReclaimNetworks {
		return p, nil, invalid
	}
	origin, err := projecthttp.BaseURL(p.APIBase)
	key, keyErr := hex.DecodeString(p.ReviewerPublicKey)
	if err != nil || strings.TrimSuffix(origin.String(), "/") != strings.TrimSuffix(base.String(), "/") ||
		keyErr != nil || len(key) != ed25519.PublicKeySize {
		return p, nil, invalid
	}
	disks := make(map[string]bool, len(p.Disks))
	for _, disk := range p.Disks {
		if !releaseIdentifier(disk.ID) || !releaseIdentifier(disk.Method) || disks[disk.ID] {
			return p, nil, invalid
		}
		disks[disk.ID] = true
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

func reclaimMaterialDeadline(p reclaimReleasePolicy, r operations.BareMetalReclaim, files signedReclaimFiles) (time.Time, bool) {
	if r.ID != p.Reclaim || r.Account != p.Account || r.Site != p.Site || r.SystemID != p.SystemID ||
		r.OwnershipRevision != p.OwnershipRevision || r.EvidenceSHA256 != files.Sanitization.SHA256 || r.CredentialStale || r.EvidenceStale ||
		(r.State != "verified" && r.State != "consumed") || !releaseIdentifier(r.Sanitizer) ||
		!releaseIdentifier(r.Requester) || !releaseIdentifier(r.Reviewer) ||
		r.Requester == r.Reviewer || r.Requester == r.Sanitizer || r.Reviewer == r.Sanitizer ||
		r.RequestedAt.Before(p.From) || r.ReviewedAt == nil || r.ReviewedAt.Before(r.RequestedAt) ||
		r.ClaimedAt == nil || r.ClaimedAt.Before(*r.ReviewedAt) ||
		r.VerifiedAt == nil || !r.ClaimedAt.Before(*r.VerifiedAt) || r.VerifiedAt.After(p.Until) {
		return time.Time{}, false
	}
	if r.State == "consumed" {
		if r.ConsumedAt == nil || r.ConsumedAt.Before(*r.VerifiedAt) || r.ConsumedAt.After(p.Until) {
			return time.Time{}, false
		}
	} else if r.ConsumedAt != nil || r.Transfer != nil {
		return time.Time{}, false
	}
	if !reclaimTransferMatches(p, r) {
		return time.Time{}, false
	}

	recovery := r.Recovery
	if p.Recovery == "" {
		return *r.VerifiedAt, recovery == nil || recovery.State == "rejected"
	}
	if recovery == nil || recovery.ID != p.Recovery || recovery.State != "verified" ||
		recovery.IsolationSHA256 != files.Isolation.SHA256 || recovery.EvidenceSHA256 != files.Sanitization.SHA256 ||
		!releaseIdentifier(recovery.Requester) || !releaseIdentifier(recovery.Reviewer) ||
		recovery.Requester == recovery.Reviewer || recovery.Requester == r.Sanitizer || recovery.Reviewer == r.Sanitizer || recovery.Reviewer == r.Requester ||
		!r.ClaimedAt.Before(recovery.RequestedAt) || recovery.ReviewedAt == nil || !recovery.RequestedAt.Before(*recovery.ReviewedAt) ||
		recovery.ReviewedAt.Before(*r.VerifiedAt) || recovery.ReviewedAt.After(p.Until) ||
		(r.Transfer != nil && r.Transfer.OccurredAt.Before(*recovery.ReviewedAt)) ||
		(r.ConsumedAt != nil && r.ConsumedAt.Before(*recovery.ReviewedAt)) {
		return time.Time{}, false
	}
	return recovery.RequestedAt, true
}

func reclaimTransferMatches(p reclaimReleasePolicy, r operations.BareMetalReclaim) bool {
	if r.Transfer == nil {
		return p.TargetProject == ""
	}
	transfer := r.Transfer
	return r.State == "consumed" && r.VerifiedAt != nil && r.ConsumedAt != nil &&
		releaseIdentifier(transfer.TargetProject) &&
		(p.TargetProject == "" || transfer.TargetProject == p.TargetProject) &&
		transfer.OwnershipRevision > r.OwnershipRevision && transfer.OwnershipRevision-r.OwnershipRevision == 1 &&
		!transfer.OccurredAt.Before(*r.VerifiedAt) && !transfer.OccurredAt.After(*r.ConsumedAt)
}
