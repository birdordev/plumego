package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
)

type composeVolumeCatalogManifest struct {
	Target    composeCatalogTarget `json:"target"`
	Name      string               `json:"name"`
	EngineSHA string               `json:"engine_sha256"`
}

func (p OperationPlan) composeVolumeCatalogManifest() (composeVolumeCatalogManifest, bool) {
	var m composeVolumeCatalogManifest
	if p.Kind != composeVolumeKind || p.Action != composeVolumeRemove || len(p.Manifest) > 2048 ||
		json.Unmarshal([]byte(p.Manifest), &m) != nil || !m.Target.valid() ||
		m.Target.Action != p.Action || m.Target.Project != p.Target || m.Target.Version != p.Version ||
		m.Target.Volume != p.Resource || !validLabel.MatchString(m.Name) || !validSHA(m.EngineSHA) ||
		m.Target.EngineSHA256 != "" && m.Target.EngineSHA256 != m.EngineSHA ||
		!validSHA(p.ArtifactSHA256) || !validSHA(p.BaselineSHA256) {
		return m, false
	}
	canonical, err := json.Marshal(m)
	return m, err == nil && string(canonical) == p.Manifest && p.SHA256 == p.composeCatalogFingerprint()
}

func prepareComposeCatalogVolume(ctx context.Context, target composeCatalogTarget, profile ComposeProfile) (*OperationPlan, error) {
	client, closeClient, err := localDockerClient(profile.Socket)
	if err != nil {
		return nil, err
	}
	defer closeClient()
	plan, err := previewComposeVolume(ctx, client, profile, target.Volume, &target)
	if err != nil {
		return nil, err
	}
	return &plan, nil
}

func verifyComposeVolumeCatalog(cfg collectorConfig, profile ComposeProfile, approved composeCatalogTarget) error {
	bundlePath := filepath.Join(profile.Directory, "bundle.json")
	for _, entry := range cfg.ComposeCatalog {
		if entry.Bundle != bundlePath || !slices.Contains(entry.VolumeCleanup, approved.Volume) {
			continue
		}
		bundle, current, err := describeComposeCatalogBundle(cfg, entry.Bundle)
		if err != nil || current != profile || bundle.SHA256 != approved.BundleSHA {
			return errors.Join(ErrConflict, err)
		}
		entry, err = cfg.bindComposeRegistries(entry, bundle.Application)
		if err != nil {
			return err
		}
		bound, err := entry.bindTarget(approved, profile)
		if err != nil || bound != approved {
			return errors.Join(ErrConflict, err)
		}
		return nil
	}
	return ErrConflict
}
