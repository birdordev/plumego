package localruntime

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var errConfig = errors.New("invalid private local inventory configuration")

type collectorConfig struct {
	LinuxHost          *linuxHostSource `json:"linux_host,omitempty"`
	OperationJournal   string           `json:"operation_journal,omitempty"`
	KubernetesReleases []string         `json:"kubernetes_releases,omitempty"`
	KubernetesProfiles []string         `json:"kubernetes_profiles,omitempty"`
	ComposeProfiles    []string         `json:"compose_profiles,omitempty"`
	TokenFile          string           `json:"token_file"`
	Docker             *dockerSource    `json:"docker,omitempty"`
	Colima             *vmSource        `json:"colima,omitempty"`
	Lima               *vmSource        `json:"lima,omitempty"`
}

type vmSource struct {
	CollectGuestStats bool     `json:"collect_guest_stats,omitempty"`
	Binary            string   `json:"binary"`
	Names             []string `json:"names"`
	ManagedHome       string   `json:"managed_home,omitempty"`
}

type dockerSource struct {
	CollectStats  bool     `json:"collect_stats,omitempty"`
	Socket        string   `json:"socket"`
	EngineID      string   `json:"engine_id"`
	Name          string   `json:"name"`
	Projects      []string `json:"projects"`
	ColimaProfile string   `json:"colima_profile,omitempty"`
}

func readCollectorConfig(path string) (collectorConfig, error) {
	var cfg collectorConfig
	data, err := privateFile(path, 16<<10)
	if err != nil {
		return cfg, err
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	var extra json.RawMessage
	if decoder.Decode(&cfg) != nil || decoder.Decode(&extra) != io.EOF || !cleanAbsolute(cfg.TokenFile) ||
		(cfg.Docker == nil && cfg.Colima == nil && cfg.Lima == nil && cfg.LinuxHost == nil && len(cfg.KubernetesProfiles) == 0) ||
		cfg.LinuxHost != nil && !cfg.LinuxHost.valid() {
		return collectorConfig{}, errConfig
	}
	if len(cfg.KubernetesProfiles) > 4 || len(cfg.KubernetesReleases) > 32 ||
		len(cfg.KubernetesReleases) != 0 && len(cfg.KubernetesProfiles) == 0 {
		return collectorConfig{}, errConfig
	}
	for _, path := range append(append([]string(nil), cfg.KubernetesProfiles...), cfg.KubernetesReleases...) {
		if !cleanAbsolute(path) {
			return collectorConfig{}, errConfig
		}
	}
	if len(cfg.ComposeProfiles) > 32 || len(cfg.ComposeProfiles) > 0 && cfg.Docker == nil {
		return collectorConfig{}, errConfig
	}
	for _, path := range cfg.ComposeProfiles {
		if !cleanAbsolute(path) {
			return collectorConfig{}, errConfig
		}
	}
	for _, vm := range []*vmSource{cfg.Colima, cfg.Lima} {
		if vm != nil && (!cleanAbsolute(vm.Binary) || !validNames(vm.Names, 32) ||
			vm.ManagedHome != "" && !cleanAbsolute(vm.ManagedHome)) {
			return collectorConfig{}, errConfig
		}
	}
	if docker := cfg.Docker; docker != nil {
		if !cleanAbsolute(docker.Socket) || !validAssetID.MatchString(docker.EngineID) ||
			!validLabel.MatchString(docker.Name) || !validNames(docker.Projects, 50) {
			return collectorConfig{}, errConfig
		}
		if docker.ColimaProfile != "" && (cfg.Colima == nil || !hasName(cfg.Colima.Names, docker.ColimaProfile)) {
			return collectorConfig{}, errConfig
		}
	}
	return cfg, nil
}

func cleanAbsolute(value string) bool {
	return filepath.IsAbs(value) && filepath.Clean(value) == value && value != "/" && !strings.ContainsRune(value, 0)
}

func validNames(values []string, maximum int) bool {
	if len(values) == 0 || len(values) > maximum {
		return false
	}
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		if !validLabel.MatchString(value) || seen[value] {
			return false
		}
		seen[value] = true
	}
	return true
}

func hasName(values []string, name string) bool {
	for _, value := range values {
		if name == value {
			return true
		}
	}
	return false
}

func privateFile(path string, maxBytes int) ([]byte, error) {
	if !cleanAbsolute(path) {
		return nil, errConfig
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errConfig
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, errConfig
	}
	defer func() { _ = file.Close() }()
	current, err := file.Stat()
	if err != nil || !os.SameFile(info, current) || !current.Mode().IsRegular() || current.Mode().Perm()&0077 != 0 {
		return nil, errConfig
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(maxBytes)+1))
	if err != nil || len(data) == 0 || len(data) > maxBytes {
		return nil, errConfig
	}
	return data, nil
}

func (cfg collectorConfig) managedOperations() bool {
	return len(cfg.ComposeProfiles) != 0 || len(cfg.KubernetesReleases) != 0 || cfg.Colima != nil && cfg.Colima.ManagedHome != "" ||
		cfg.Lima != nil && cfg.Lima.ManagedHome != ""
}

func (cfg collectorConfig) expandedSampleBudget() bool {
	return len(cfg.KubernetesProfiles) != 0 || cfg.Docker != nil && cfg.Docker.CollectStats ||
		cfg.Colima != nil && cfg.Colima.CollectGuestStats || cfg.Lima != nil && cfg.Lima.CollectGuestStats
}
