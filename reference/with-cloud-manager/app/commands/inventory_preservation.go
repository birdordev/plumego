package commands

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
)

const (
	maxInventoryPreservationManifest = 256 << 10
	maxInventoryPreservationReport   = 512 << 10
)

type inventoryPreservationManifest struct {
	Version int                           `json:"version"`
	Tenant  string                        `json:"tenant"`
	Project string                        `json:"project"`
	Assets  []inventory.PreservationAsset `json:"assets"`
}

type inventoryPreservationFinding struct {
	inventory.PreservationObservation
	State string `json:"state"`
}

type inventoryPreservationReport struct {
	Version        int                            `json:"version"`
	Phase          string                         `json:"phase"`
	Tenant         string                         `json:"tenant"`
	Project        string                         `json:"project"`
	ManifestSHA256 string                         `json:"manifest_sha256"`
	BuildRevision  string                         `json:"build_revision,omitempty"`
	AsOf           time.Time                      `json:"as_of"`
	BaselineSHA256 string                         `json:"baseline_sha256,omitempty"`
	Findings       []inventoryPreservationFinding `json:"findings"`
	ThresholdMet   bool                           `json:"threshold_met"`
}

func ValidInventoryPreservationCommand(args []string) bool {
	switch len(args) {
	case 2:
	case 4:
		if args[2] != "--baseline" || args[3] == "" {
			return false
		}
	default:
		return false
	}
	return models.ValidRequestSegment(args[0]) && models.ValidRequestSegment(args[1])
}

// RunInventoryPreservation 核对批准资产在同一项目盘点账本中的观测和移除历史。
func RunInventoryPreservation(parent context.Context, store inventory.Store, args []string, token string, input io.Reader, output io.Writer) error {
	if !ValidInventoryPreservationCommand(args) {
		return errors.New("usage: cloud-manager verify-inventory-preservation TENANT PROJECT [--baseline FILE]")
	}
	if !projecthttp.ValidToken(token) {
		return errors.New("CLOUD_MANAGER_API_TOKEN is required")
	}
	payload, err := projecthttp.ReadInput(input, maxInventoryPreservationManifest)
	if err != nil {
		return err
	}
	scope := identity.Scope{Tenant: args[0], Project: args[1]}
	manifest, ok := decodeInventoryPreservationManifest(payload, scope.Tenant, scope.Project)
	if !ok {
		return errors.New("invalid inventory preservation manifest")
	}
	result := inventoryPreservationReport{Version: 1, Phase: "baseline", Tenant: scope.Tenant, Project: scope.Project,
		ManifestSHA256: releaseSHA256(payload), BuildRevision: models.CurrentBuildRevision(), ThresholdMet: true,
		Findings: make([]inventoryPreservationFinding, 0, len(manifest.Assets))}
	var baseline inventoryPreservationReport
	if len(args) == 4 {
		data, err := readReleaseFile(args[3], maxInventoryPreservationReport)
		if err != nil || !models.DecodeUniqueJSONObject(data, &baseline, true) || !baseline.validBaseline(result, manifest.Assets) {
			return errors.New("invalid or mismatched inventory preservation baseline")
		}
		result.Phase, result.BaselineSHA256 = "verification", releaseSHA256(data)
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	snapshot, err := store.InventoryPreservation(ctx, token, scope, manifest.Assets)
	if err != nil {
		if errors.Is(err, identity.ErrUnauthenticated) || errors.Is(err, identity.ErrForbidden) {
			return err
		}
		return errors.New("could not read inventory preservation snapshot from the primary database")
	}
	if len(snapshot.Observations) != len(manifest.Assets) || !snapshot.AsOf.After(baseline.AsOf) {
		return errors.New("inventory preservation snapshot does not follow the baseline")
	}
	result.AsOf = snapshot.AsOf.UTC()
	for i, now := range snapshot.Observations {
		if now.Name != manifest.Assets[i].Name {
			return errors.New("inventory preservation snapshot does not match the manifest")
		}
		var state string
		if result.Phase == "verification" {
			state = verifyPreservedAsset(baseline.Findings[i].PreservationObservation, now, baseline.AsOf, result.AsOf)
			result.ThresholdMet = result.ThresholdMet && state == "preserved"
		} else {
			state = preservationBaselineState(now)
			result.ThresholdMet = result.ThresholdMet && state == "baseline_observed"
		}
		result.Findings = append(result.Findings, inventoryPreservationFinding{PreservationObservation: now, State: state})
	}
	if err := json.NewEncoder(output).Encode(result); err != nil {
		return err
	}
	if !result.ThresholdMet {
		return errors.New("inventory preservation threshold not met")
	}
	return nil
}

func decodeInventoryPreservationManifest(data []byte, tenant, project string) (inventoryPreservationManifest, bool) {
	var manifest inventoryPreservationManifest
	ok := models.DecodeUniqueJSONObject(data, &manifest, true) && manifest.Version == 1 &&
		manifest.Tenant == tenant && manifest.Project == project && inventory.ValidPreservationAssets(manifest.Assets)
	return manifest, ok
}

func (b inventoryPreservationReport) validBaseline(expected inventoryPreservationReport, assets []inventory.PreservationAsset) bool {
	if b.Version != expected.Version || b.Phase != "baseline" || b.Tenant != expected.Tenant || b.Project != expected.Project ||
		b.ManifestSHA256 != expected.ManifestSHA256 || b.BuildRevision != expected.BuildRevision || !b.ThresholdMet ||
		b.AsOf.IsZero() || b.BaselineSHA256 != "" || len(b.Findings) != len(assets) {
		return false
	}
	for i, item := range b.Findings {
		if item.Name != assets[i].Name || item.State != "baseline_observed" || !item.Current || item.Generation < 1 ||
			item.CredentialRevision < 1 || item.RemovedCount < 0 || item.MissingCount < 0 ||
			!validReleaseHex(item.ScopeSHA256, sha256.Size) || !validReleaseHex(item.RemovedSHA256, sha256.Size) {
			return false
		}
	}
	return true
}

func preservationBaselineState(now inventory.PreservationObservation) string {
	switch {
	case now.RemovedSHA256 == "":
		return "unavailable"
	case now.ScopeSHA256 == "":
		return "history_inconsistent"
	case !now.Current:
		return "not_observed"
	default:
		return "baseline_observed"
	}
}

func verifyPreservedAsset(before, after inventory.PreservationObservation, baselineAt, verifiedAt time.Time) string {
	switch {
	case after.RemovedSHA256 == "":
		return "unavailable"
	case after.ScopeSHA256 == "":
		return "history_inconsistent"
	case after.ScopeSHA256 != before.ScopeSHA256:
		return "scope_changed"
	case after.RemovedCount != before.RemovedCount || after.RemovedSHA256 != before.RemovedSHA256:
		return "removal_history_changed"
	case after.MissingCount < before.MissingCount || after.CredentialRevision < before.CredentialRevision:
		return "history_inconsistent"
	case !after.Current:
		return "not_observed"
	case !completedPreservationScans(before, after, baselineAt, verifiedAt):
		return "insufficient_complete_scans"
	default:
		return "preserved"
	}
}

func completedPreservationScans(before, after inventory.PreservationObservation, baselineAt, verifiedAt time.Time) bool {
	start, done := after.PreviousStarted, after.PreviousCompleted
	latestStart, latestDone := after.LatestStarted, after.LatestCompleted
	return after.Generation-before.Generation >= 2 && start != nil && done != nil && latestStart != nil && latestDone != nil &&
		!start.Before(baselineAt) && !done.Before(*start) && !latestStart.Before(*done) &&
		!latestDone.Before(*latestStart) && !latestDone.After(verifiedAt)
}
