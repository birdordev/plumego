package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"with-cloud-manager/app/delivery"
)

const maxComposeCatalogBundles = 16
const maxComposeRevisionRoots = 4
const maxComposeVolumeCleanup = 8

type composeCatalogEntry struct {
	Bundle              string            `json:"bundle"`
	Actions             []string          `json:"actions"`
	RegistryCredentials map[string]string `json:"registry_credentials,omitempty"`
	RegistryRefs        []string          `json:"registry_refs,omitempty"`
	ConfigurationRoot   string            `json:"configuration_revisions,omitempty"`
	VolumeCleanup       []string          `json:"volume_cleanup,omitempty"`
	uninstallGateways   []string
}

type composeCatalogTarget struct {
	Project      string `json:"project"`
	Version      string `json:"version"`
	Template     string `json:"template"`
	Runtime      string `json:"runtime"`
	LoopbackPort int    `json:"loopback_port"`
	Action       string `json:"action"`
	BundleSHA    string `json:"bundle_sha256"`
	Generation   string `json:"generation"`
	Editable     bool   `json:"editable,omitempty"`
	Volume       string `json:"volume,omitempty"`
	EngineSHA256 string `json:"engine_sha256,omitempty"`
	KeyVersion   int    `json:"key_version,omitempty"`
}

func validComposeCatalogTemplate(name string) bool {
	return slices.ContainsFunc(delivery.Catalog(), func(t delivery.Template) bool { return t.Name == name })
}

func composeCatalogKey(project, version, action string) string {
	return digest([]byte("compose-catalog-v1\x00" + project + "\x00" + version + "\x00" + action))
}

func (t composeCatalogTarget) key() string {
	if t.KeyVersion == 2 {
		return digest([]byte(strings.Join([]string{
			"compose-catalog-v2", t.Project, t.Version, t.Action, t.Runtime, t.EngineSHA256, t.Volume,
		}, "\x00")))
	}
	return t.legacyKey()
}

func (t composeCatalogTarget) legacyKey() string {
	key := composeCatalogKey(t.Project, t.Version, t.Action)
	if t.Volume == "" {
		return key
	}
	return digest([]byte(key + "\x00" + t.Volume))
}

func (t composeCatalogTarget) valid() bool {
	validAction := composeCatalogAction(t.Action) && t.Volume == "" ||
		t.Action == composeVolumeRemove && validLabel.MatchString(t.Volume) && !delivery.IsComposeRevision(t.Version)
	return validLabel.MatchString(t.Project) && validLabel.MatchString(t.Version) && validComposeCatalogTemplate(t.Template) &&
		(t.Runtime == "docker" || t.Runtime == "podman") && validAction &&
		(t.EngineSHA256 == "" || validSHA(t.EngineSHA256)) &&
		(t.KeyVersion == 0 || t.KeyVersion == 2 && t.EngineSHA256 != "") &&
		(!t.Editable || t.Action == "recreate" && !delivery.IsComposeRevision(t.Version)) &&
		t.LoopbackPort >= 1024 && t.LoopbackPort <= 65535 && validSHA(t.BundleSHA) && validSHA(t.Generation)
}

func (t composeCatalogTarget) matchesApproval(approved composeCatalogTarget, engine string) bool {
	if approved.KeyVersion > t.KeyVersion || approved.EngineSHA256 != "" && approved.EngineSHA256 != t.EngineSHA256 ||
		t.EngineSHA256 != "" && t.EngineSHA256 != engine {
		return false
	}
	// 既有审批通过解析后的计划和配置代次绑定引擎。
	t.EngineSHA256, approved.EngineSHA256 = "", ""
	t.KeyVersion, approved.KeyVersion = 0, 0
	return t == approved
}

func (cfg collectorConfig) validComposeCatalog() bool {
	if len(cfg.ComposeCatalog) > maxComposeCatalogBundles ||
		len(cfg.ComposeCatalog) != 0 && (cfg.OperationWorkers == 0 || !cleanAbsolute(cfg.OperationJournal) || len(cfg.ComposeProfiles) == 0) {
		return false
	}
	seen := make(map[string]bool, len(cfg.ComposeCatalog))
	revisions := make(map[string]bool, maxComposeRevisionRoots)
	for _, entry := range cfg.ComposeCatalog {
		if !cleanAbsolute(entry.Bundle) || len(entry.Actions)+len(entry.VolumeCleanup) == 0 || len(entry.Actions) > 6 ||
			len(entry.VolumeCleanup) != 0 && !validNames(entry.VolumeCleanup, maxComposeVolumeCleanup) || seen[entry.Bundle] {
			return false
		}
		seen[entry.Bundle] = true
		if entry.ConfigurationRoot != "" {
			root := entry.ConfigurationRoot
			if len(revisions) >= maxComposeRevisionRoots || !cleanAbsolute(root) || revisions[root] {
				return false
			}
			revisions[root] = true
		}
		bindings, err := cfg.RegistryProfiles.resolve(entry.RegistryRefs, entry.RegistryCredentials)
		if err != nil || len(bindings) > 3 {
			return false
		}
		for authority, file := range bindings {
			if authority == "" || registryAuthority(authority+"/image") != authority || !cleanAbsolute(file) {
				return false
			}
		}
		actions := make(map[string]bool, len(entry.Actions))
		for _, action := range entry.Actions {
			if !composeCatalogAction(action) || actions[action] {
				return false
			}
			actions[action] = true
		}
	}
	return true
}

func describeComposeCatalogBundle(cfg collectorConfig, path string) (delivery.ComposeBundle, ComposeProfile, error) {
	bundle, err := delivery.ReadComposeBundle(path)
	if err != nil {
		return bundle, ComposeProfile{}, err
	}
	input := OperationPlan{Kind: "compose", Target: bundle.Application.Name, Version: bundle.Application.Version}
	engine := composeProfileEngine{runtime: normalizedComposeRuntime(bundle.Target.Runtime), sha: digest([]byte(bundle.Target.EngineID))}
	profile, err := findComposeProfileOnEngine(cfg, input, engine)
	if err != nil {
		return bundle, profile, err
	}
	raw, err := privateFile(bundle.Profile, 4096)
	if err != nil {
		return bundle, profile, err
	}
	expected, err := decodeComposeProfile(raw, input.Target)
	if err != nil || expected != profile {
		return bundle, profile, errors.Join(ErrConflict, err)
	}
	return bundle, profile, nil
}

func composeCatalogEntries(ctx context.Context, cfg collectorConfig) (composeCatalogTargets, map[string]composeCatalogEntry, error) {
	targets := make(composeCatalogTargets)
	entries := make(map[string]composeCatalogEntry)
	definitions, catalogErr := composeCatalogDefinitions(ctx, cfg)
	for _, entry := range definitions {
		if err := ctx.Err(); err != nil {
			return targets, entries, errors.Join(catalogErr, err)
		}
		bundle, profile, err := describeComposeCatalogBundle(cfg, entry.Bundle)
		if err != nil {
			catalogErr = errors.Join(catalogErr, err)
			continue
		}
		entry, err = cfg.bindComposeRegistries(entry, bundle.Application)
		if err != nil {
			catalogErr = errors.Join(catalogErr, err)
			continue
		}
		runtime := profile.Runtime
		if runtime == "" {
			runtime = "docker"
		}
		base := composeCatalogTarget{Project: bundle.Application.Name, Version: bundle.Application.Version,
			Template: bundle.Application.Template, Runtime: runtime, LoopbackPort: bundle.Target.Port, BundleSHA: bundle.SHA256,
			EngineSHA256: digest([]byte(profile.EngineID)), KeyVersion: 2}
		definitions := make([]composeCatalogTarget, 0, len(entry.Actions)+len(entry.VolumeCleanup))
		for _, action := range entry.Actions {
			t := base
			t.Action, t.Editable = action, action == "recreate" && entry.ConfigurationRoot != ""
			definitions = append(definitions, t)
		}
		for _, volume := range entry.VolumeCleanup {
			t := base
			t.Action, t.Volume = composeVolumeRemove, volume
			definitions = append(definitions, t)
		}
		for _, t := range definitions {
			policy := entry
			if t.Action == composeUninstallAction {
				policy.uninstallGateways = slices.Clone(cfg.GatewayProfiles)
				slices.Sort(policy.uninstallGateways)
			}
			key := t.key()
			if _, exists := targets[key]; exists {
				return make(composeCatalogTargets), nil, errors.Join(catalogErr, ErrConflict)
			}
			target, err := policy.bindTarget(t, profile)
			if err != nil {
				return make(composeCatalogTargets), nil, errors.Join(catalogErr, err)
			}
			targets[key], entries[key] = target, policy
		}
	}
	if !targets.valid() {
		return make(composeCatalogTargets), nil, errors.Join(catalogErr, ErrInvalid)
	}
	return targets, entries, catalogErr
}

func (entry composeCatalogEntry) bindTarget(target composeCatalogTarget, profile ComposeProfile) (composeCatalogTarget, error) {
	engine := target.EngineSHA256
	keyVersion := target.KeyVersion
	if engine != "" && engine != digest([]byte(profile.EngineID)) {
		return composeCatalogTarget{}, ErrConflict
	}
	// 私有配置已经将引擎身份纳入代次摘要。
	target.EngineSHA256 = ""
	target.KeyVersion = 0
	target.Generation = ""
	raw, err := json.Marshal(struct {
		Target              composeCatalogTarget
		Profile             ComposeProfile
		RegistryCredentials map[string]string `json:",omitempty"`
		RegistryRefs        []string          `json:",omitempty"`
		ConfigurationRoot   string            `json:",omitempty"`
		UninstallGateways   []string          `json:",omitempty"`
	}{target, profile, entry.RegistryCredentials, entry.RegistryRefs, entry.ConfigurationRoot, entry.uninstallGateways})
	if err != nil {
		return composeCatalogTarget{}, err
	}
	target.Generation = digest(raw)
	target.EngineSHA256 = engine
	target.KeyVersion = keyVersion
	return target, nil
}
