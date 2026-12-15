package localruntime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"with-cloud-manager/app/delivery"
)

func composeCatalogDefinitions(ctx context.Context, cfg collectorConfig) ([]composeCatalogEntry, error) {
	entries := slices.Clone(cfg.ComposeCatalog)
	var loadErr error
	for _, anchor := range cfg.ComposeCatalog {
		if anchor.ConfigurationRoot == "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return entries, errors.Join(loadErr, err)
		}
		base, err := configuredComposeAnchor(cfg, anchor)
		if err != nil {
			loadErr = errors.Join(loadErr, err)
			continue
		}
		versions, err := delivery.ComposeRevisionVersions(anchor.ConfigurationRoot, base.Application.Name)
		if err != nil {
			loadErr = errors.Join(loadErr, err)
			continue
		}
		actions := slices.DeleteFunc(slices.Clone(anchor.Actions), func(action string) bool {
			return action != "start" && action != "stop" && action != "rollback" && action != composeUninstallAction
		})
		if len(actions) == 0 {
			continue
		}
		for _, version := range versions {
			bundle, err := delivery.ReadComposeRevision(base, anchor.ConfigurationRoot, version)
			if err != nil {
				loadErr = errors.Join(loadErr, err)
				continue
			}
			generated := anchor
			generated.ConfigurationRoot = ""
			generated.Bundle = filepath.Join(filepath.Dir(bundle.Profile), "bundle.json")
			generated.Actions = actions
			generated.VolumeCleanup = nil
			entries = append(entries, generated)
		}
	}
	return entries, loadErr
}

func configuredComposeAnchor(cfg collectorConfig, entry composeCatalogEntry) (delivery.ComposeBundle, error) {
	base, err := delivery.ReadComposeBundle(entry.Bundle)
	if err != nil || !slices.Contains(cfg.ComposeProfiles, base.Profile) || delivery.IsComposeRevision(base.Application.Version) {
		return delivery.ComposeBundle{}, errors.Join(ErrConflict, err)
	}
	return base, nil
}

func findComposeRevision(cfg collectorConfig, plan OperationPlan, engine composeProfileEngine) (delivery.ComposeBundle, bool, error) {
	if !delivery.IsComposeRevision(plan.Version) {
		return delivery.ComposeBundle{}, false, nil
	}
	var result delivery.ComposeBundle
	var loadErr error
	for _, anchor := range cfg.ComposeCatalog {
		if anchor.ConfigurationRoot == "" {
			continue
		}
		base, err := configuredComposeAnchor(cfg, anchor)
		if err != nil {
			loadErr = errors.Join(loadErr, err)
			continue
		}
		if base.Application.Name != plan.Target || !engine.matches(base.Target.Runtime, base.Target.EngineID) {
			continue
		}
		bundle, err := delivery.ReadComposeRevision(base, anchor.ConfigurationRoot, plan.Version)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			loadErr = errors.Join(loadErr, err)
			continue
		}
		if result.Profile != "" {
			return delivery.ComposeBundle{}, false, ErrConflict
		}
		result = bundle
	}
	if result.Profile != "" {
		return result, true, nil
	}
	return delivery.ComposeBundle{}, false, loadErr
}
