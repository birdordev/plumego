package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"with-cloud-manager/app/delivery"
)

const composeDiffLimit = 64
const composeDiffPathLimit = 96

type composeConfigDiff struct {
	Baseline       string                `json:"baseline"`
	CurrentVersion string                `json:"current_version,omitempty"`
	Changes        []composeConfigChange `json:"changes"`
}

type composeConfigChange struct {
	Path   string `json:"path"`
	Change string `json:"change"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

type missingComposeValue struct{}

func composeValueAt(object map[string]any, key string) any {
	value, exists := object[key]
	if !exists {
		return missingComposeValue{}
	}
	return value
}

func previewComposeDiff(ctx context.Context, cfg collectorConfig, target ComposePlan, profile ComposeProfile,
	state composeCatalogState, candidate []byte,
) (composeConfigDiff, error) {
	result := composeConfigDiff{Baseline: "initial", Changes: []composeConfigChange{}}
	var before = map[string]any{}
	if state.configuration != "" {
		result.Baseline = "verified"
		baseline := candidate
		result.CurrentVersion = target.Version
		if state.configuration != target.ConfigSHA256 {
			var err error
			baseline, err = readInstalledComposeConfig(ctx, cfg, profile, state)
			if err != nil {
				if ctx.Err() != nil {
					return composeConfigDiff{}, errors.Join(err, ctx.Err())
				}
				return composeConfigDiff{Baseline: "unavailable", Changes: []composeConfigChange{}}, nil
			}
			result.CurrentVersion = state.version
		}
		if err := json.Unmarshal(baseline, &before); err != nil {
			return composeConfigDiff{}, err
		}
	}
	var after map[string]any
	if err := json.Unmarshal(candidate, &after); err != nil {
		return composeConfigDiff{}, err
	}
	result.Changes = appendComposeConfigChanges(result.Changes, "", before, after)
	if len(result.Changes) > composeDiffLimit {
		return composeConfigDiff{}, errors.Join(ErrConflict, errors.New("compose configuration changes exceed approval capacity"))
	}
	return result, nil
}

func readInstalledComposeConfig(ctx context.Context, cfg collectorConfig, target ComposeProfile, state composeCatalogState) ([]byte, error) {
	if !validLabel.MatchString(state.version) {
		return nil, ErrMissing
	}
	engine := composeProfileEngine{runtime: normalizedComposeRuntime(target.Runtime), sha: digest([]byte(target.EngineID))}
	if delivery.IsComposeRevision(state.version) {
		plan := OperationPlan{Kind: "compose", Target: target.Project, Version: state.version}
		bundle, found, err := findComposeRevision(cfg, plan, engine)
		if err != nil {
			return nil, err
		}
		if found {
			return readComposeBaseline(ctx, cfg, target, state, bundle)
		}
	}
	entries, catalogErr := composeCatalogDefinitions(ctx, cfg)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, errors.Join(err, catalogErr)
		}
		bundle, err := delivery.ReadComposeBundle(entry.Bundle)
		if err != nil {
			catalogErr = errors.Join(catalogErr, err)
			continue
		}
		if bundle.Application.Version != state.version || bundle.Application.Name != target.Project ||
			!engine.matches(bundle.Target.Runtime, bundle.Target.EngineID) {
			continue
		}
		return readComposeBaseline(ctx, cfg, target, state, bundle)
	}
	return nil, errors.Join(ErrMissing, catalogErr)
}

func readComposeBaseline(ctx context.Context, cfg collectorConfig, target ComposeProfile, state composeCatalogState,
	bundle delivery.ComposeBundle,
) ([]byte, error) {
	engine := composeProfileEngine{runtime: normalizedComposeRuntime(target.Runtime), sha: digest([]byte(target.EngineID))}
	profile, err := findComposeProfileOnEngine(cfg, OperationPlan{Kind: "compose", Target: target.Project, Version: state.version}, engine)
	if err != nil {
		return nil, err
	}
	if profile.File != filepath.Join(filepath.Dir(bundle.Profile), "compose.json") || profile.Socket != target.Socket ||
		profile.EngineID != target.EngineID || profile.Runtime != target.Runtime || profile.Binary != target.Binary {
		return nil, ErrConflict
	}
	raw, err := profile.run(ctx, "config", "--format", "json")
	if err != nil || digest(raw) != state.configuration {
		return nil, errors.Join(ErrConflict, err)
	}
	return raw, nil
}

func appendComposeConfigChanges(changes []composeConfigChange, path string, before, after any) []composeConfigChange {
	if reflect.DeepEqual(before, after) {
		return changes
	}
	old, wasObject := before.(map[string]any)
	next, isObject := after.(map[string]any)
	_, beforeMissing := before.(missingComposeValue)
	_, afterMissing := after.(missingComposeValue)
	if (wasObject || beforeMissing) && (isObject || afterMissing) && len(old)+len(next) > 0 {
		switch {
		case composeTitleEnvironment(path):
			oldTitle := composeValueAt(old, "SITE_TITLE")
			nextTitle := composeValueAt(next, "SITE_TITLE")
			old, next = maps.Clone(old), maps.Clone(next)
			delete(old, "SITE_TITLE")
			delete(next, "SITE_TITLE")
			if !reflect.DeepEqual(old, next) && len(old)+len(next) > 0 {
				changes = append(changes, composeConfigDelta(path, before, after))
			}
			if !reflect.DeepEqual(oldTitle, nextTitle) {
				changes = append(changes, composeConfigDelta(path+"/SITE_TITLE", oldTitle, nextTitle))
			}
			return changes
		case path == "" || path == "/networks" || path == "/volumes" || path == "/services" ||
			strings.HasPrefix(path, "/services/") && strings.Count(path, "/") == 2:
			keys := make(map[string]any, len(old)+len(next))
			maps.Copy(keys, old)
			maps.Copy(keys, next)
			ordered := slices.Sorted(maps.Keys(keys))
			for _, key := range ordered {
				if !validLabel.MatchString(key) || len(path)+1+len(key) > composeDiffPathLimit {
					return append(changes, composeConfigDelta(path, before, after))
				}
			}
			for _, key := range ordered {
				changes = appendComposeConfigChanges(changes, path+"/"+key, composeValueAt(old, key), composeValueAt(next, key))
			}
			return changes
		}
	}
	return append(changes, composeConfigDelta(path, before, after))
}

func composeTitleEnvironment(path string) bool {
	return path == "/services/web/environment"
}

func composeConfigDelta(path string, before, after any) composeConfigChange {
	if path == "" {
		path = "/"
	}
	change := "changed"
	_, beforeMissing := before.(missingComposeValue)
	_, afterMissing := after.(missingComposeValue)
	switch {
	case beforeMissing:
		change = "added"
	case afterMissing:
		change = "removed"
	}
	return composeConfigChange{Path: path, Change: change, Before: publicComposeDiffValue(path, before), After: publicComposeDiffValue(path, after)}
}

func publicComposeDiffValue(path string, value any) string {
	text, ok := value.(string)
	if isComposeTuningPath(path) {
		return publicComposeTuningValue(path, value)
	}
	if !ok {
		return ""
	}
	switch {
	case path == "/name" && validLabel.MatchString(text):
		return text
	case path == "/services/web/environment/SITE_TITLE" && len(text) <= 120 && !strings.ContainsAny(text, "\r\n\x00$"):
		return text
	case strings.HasPrefix(path, "/services/") && strings.HasSuffix(path, "/image") &&
		strings.Count(path, "/") == 3 && delivery.ValidPinnedImage(text):
		return text
	default:
		return ""
	}
}

func isComposeTuningPath(path string) bool {
	rest, ok := strings.CutPrefix(path, "/services/")
	service, key, found := strings.Cut(rest, "/")
	return ok && found && (service == "web" || service == "php" || service == "database") &&
		(key == "restart" || key == "mem_limit" || key == "cpus")
}

func publicComposeTuningValue(path string, value any) string {
	var text string
	switch v := value.(type) {
	case string:
		text = v
	case float64:
		text = strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return ""
	}
	switch {
	case strings.HasSuffix(path, "/restart"):
		if slices.Contains([]string{"no", "always", "unless-stopped", "on-failure"}, text) {
			return text
		}
	case strings.HasSuffix(path, "/cpus"):
		if n, err := strconv.ParseFloat(text, 64); err == nil && n > 0 && n <= 32 && strconv.FormatFloat(n, 'f', -1, 64) == text {
			return text
		}
	case strings.HasSuffix(path, "/mem_limit"):
		if n, err := strconv.ParseUint(text, 10, 64); err == nil && n > 0 && n <= 65536<<20 && strconv.FormatUint(n, 10) == text {
			return text
		}
	}
	return ""
}

func (d *composeConfigDiff) valid(action, current string) bool {
	if d == nil {
		return true
	}
	if d.Changes == nil || len(d.Changes) > composeDiffLimit ||
		(action == "start" || action == "stop") && len(d.Changes) != 0 ||
		(d.CurrentVersion != "" && !validLabel.MatchString(d.CurrentVersion)) {
		return false
	}
	switch d.Baseline {
	case "initial":
		if current != "" || action != "install" || d.CurrentVersion != "" {
			return false
		}
	case "verified":
		if current == "" || d.CurrentVersion == "" {
			return false
		}
	case "unavailable":
		return current != "" && d.CurrentVersion == "" && len(d.Changes) == 0
	default:
		return false
	}
	seen := make(map[string]bool, len(d.Changes))
	for _, item := range d.Changes {
		if !validComposeDiffPath(item.Path) || seen[item.Path] ||
			publicComposeDiffValue(item.Path, item.Before) != item.Before || publicComposeDiffValue(item.Path, item.After) != item.After {
			return false
		}
		seen[item.Path] = true
		switch item.Change {
		case "added":
			if item.Before != "" {
				return false
			}
		case "removed":
			if item.After != "" || d.Baseline == "initial" {
				return false
			}
		case "changed":
			if d.Baseline == "initial" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func validComposeDiffPath(path string) bool {
	if path == "/" {
		return true
	}
	name, ok := strings.CutPrefix(path, "/")
	if !ok || len(path) > composeDiffPathLimit {
		return false
	}
	parts := strings.Split(name, "/")
	if len(parts) > 4 {
		return false
	}
	for _, part := range parts {
		if !validLabel.MatchString(part) {
			return false
		}
	}
	return true
}
