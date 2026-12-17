package localruntime

import (
	"context"
	"net/http"
	"strings"

	"with-cloud-manager/internal/kiri"
)

type KiriObservation struct {
	Environments []KiriEnvironment `json:"environments,omitempty"`
	LimitsProbed bool              `json:"limits_probed"`
	Version      string            `json:"version"`
	Awake        bool              `json:"awake"`
	Stopped      bool              `json:"stopped"`
	ReadOnly     bool              `json:"read_only"`
	AgentBytes   int64             `json:"agent_bytes"`
	UsedBytes    int64             `json:"used_bytes"`
	OOMKills     int64             `json:"oom_kills"`
}

func (k KiriObservation) valid() bool {
	if len(k.Environments) > maxMonitoredContainers {
		return false
	}
	seen := map[string]bool{}
	for _, env := range k.Environments {
		machine := env.Kind == "machine" && strings.HasPrefix(env.Name, "machine-") && validLabel.MatchString(strings.TrimPrefix(env.Name, "machine-"))
		cluster := env.Kind == "k3s" && env.Name == "kiri-k8s"
		if seen[env.Name] || !validLabel.MatchString(env.Name) || (!machine && !cluster) || runtimeState(env.State) != env.State {
			return false
		}
		seen[env.Name] = true
	}
	return validLabel.MatchString(k.Version) && k.AgentBytes >= 0 && k.UsedBytes >= 0 && k.OOMKills >= 0
}

type dockerEngineInfo struct {
	CPUCfsPeriod, CPUCfsQuota, MemoryLimit                       bool
	ID, DockerRootDir, Name, OSType, Architecture, ServerVersion string
	NCPU, MemTotal                                               int64
	OperatingSystem, DefaultRuntime, KiriVersion                 string
	KiriVmAwake, KiriStopped, KiriStorageReadOnly                bool
	KiriAgentMemory, KiriMemoryUsed, KiriOomKills                int64
	Kiri                                                         *KiriObservation `json:"-"`
}

// 所有依赖引擎身份的读取都必须重新核对标记，不能按 socket 路径缓存。
func readEngineInfo(ctx context.Context, client *http.Client, base string) (dockerEngineInfo, error) {
	var info dockerEngineInfo
	if err := dockerGet(ctx, client, base, "/info", "", &info); err != nil {
		return dockerEngineInfo{}, err
	}
	if info.ID != "kiri" && info.KiriVersion == "" && info.OperatingSystem != "Kiri" {
		if strings.HasPrefix(info.ID, kiri.Prefix) {
			return dockerEngineInfo{}, errObservation
		}
		return info, nil
	}
	k := &KiriObservation{Version: info.KiriVersion, Awake: info.KiriVmAwake, Stopped: info.KiriStopped, ReadOnly: info.KiriStorageReadOnly, AgentBytes: info.KiriAgentMemory, UsedBytes: info.KiriMemoryUsed, OOMKills: info.KiriOomKills}
	if info.ID != "kiri" || info.OperatingSystem != "Kiri" || info.DefaultRuntime != "kiri" || info.OSType != "linux" || !k.valid() {
		return dockerEngineInfo{}, errObservation
	}
	var marker kiri.Marker
	if err := dockerGet(ctx, client, base, "/volumes/"+kiri.MarkerName, "", &marker); err != nil {
		return dockerEngineInfo{}, errObservation
	}
	bound, err := marker.Identity()
	if err != nil {
		return dockerEngineInfo{}, errObservation
	}
	k.LimitsProbed = marker.Labels["dev.plumego.kiri.limits"] == k.Version
	info.ID, info.Kiri = bound, k
	info.ServerVersion = k.Version
	return info, nil
}

// Kiri 的开发机和单节点集群共享容器资源，按已批准的完整容器名展示，不重复汇总容量。
type KiriEnvironment struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	State string `json:"state"`
}

func (k *KiriObservation) collectEnvironments(ctx context.Context, client *http.Client, base string, cfg dockerSource) error {
	if !cfg.Monitor || len(cfg.Containers) == 0 {
		return nil
	}
	var containers []dockerContainer
	if err := dockerGet(ctx, client, base, "/containers/json", "all=1", &containers); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, c := range containers {
		if c.Labels[projectLabel] != "" || len(c.Names) != 1 || !cfg.allowsContainer(c.Labels, c.Names) {
			continue
		}
		name := strings.TrimPrefix(c.Names[0], "/")
		machine := c.Labels["dev.kiri.machine"]
		env := KiriEnvironment{Name: name, State: runtimeState(c.State)}
		switch {
		case name == "kiri-k8s" && c.Labels["dev.kiri.k8s"] == "1":
			env.Kind = "k3s"
		case validLabel.MatchString(machine) && name == "machine-"+machine:
			env.Kind = "machine"
		default:
			continue
		}
		if seen[name] || !validSHA(c.ID) {
			return errObservation
		}
		seen[name] = true
		k.Environments = append(k.Environments, env)
	}
	return nil
}
