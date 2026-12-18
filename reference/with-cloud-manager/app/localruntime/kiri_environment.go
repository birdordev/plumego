package localruntime

import (
	"context"
	"net/url"
	"os/exec"
	"strings"
	"time"
)

func (j kiriJob) cluster(ctx context.Context) ([]Resource, error) {
	source, err := loadKubernetesSource(j.ClusterProfile)
	if err != nil {
		return nil, err
	}
	endpoint, err := url.Parse(source.Endpoint)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() != "127.0.0.1" || endpoint.Port() == "" {
		return nil, errConfig
	}
	node, err := j.instance(ctx)
	if err != nil || node.State.Status != "running" || node.Config.Labels["dev.kiri.k8s.port"] != endpoint.Port() || !j.verify(ctx) {
		return nil, errObservation
	}
	items, err := collectKubernetes(ctx, source)
	after, check := j.instance(ctx)
	if err != nil || check != nil || after.ID != node.ID || !j.verify(ctx) {
		return nil, errObservation
	}
	return items, nil
}

// 集群未启动时仅保留容器层观察，避免把上一次的节点当成仍在线。
func (cfg collectorConfig) kiriClusters(ctx context.Context) ([]Resource, error) {
	var items []Resource
	for _, path := range cfg.KiriProfiles {
		p, err := readKiriProfile(path)
		if err != nil {
			return nil, err
		}
		if p.Action != "k3s-start" || p.ClusterProfile == "" {
			continue
		}
		j, closeClient, err := cfg.openKiri(p.Name)
		if err != nil {
			return nil, err
		}
		node, err := j.instance(ctx)
		if err == nil && node.State.Status == "running" {
			var observed []Resource
			observed, err = j.cluster(ctx)
			items = append(items, observed...)
		}
		closeClient()
		if err != nil {
			return nil, err
		}
	}
	return items, nil
}

func (j kiriJob) environment(ctx context.Context) (string, bool) {
	var cmd *exec.Cmd
	switch j.Action {
	case "machine-create", "machine-lease":
		cmd = j.command(ctx, j.Binary, "machine", "create", j.Target, "--distro", j.Distro)
	case "machine-start", "machine-stop":
		cmd = j.docker(ctx, strings.TrimPrefix(j.Action, "machine-"), j.baseline)
	case "machine-delete":
		cmd = j.docker(ctx, "rm", "--force", "--volumes", j.baseline)
	case "k3s-start", "k3s-stop", "k3s-delete":
		cmd = j.command(ctx, j.Binary, "k8s", strings.TrimPrefix(j.Action, "k3s-"))
	default:
		return "", false
	}
	if j.Action == "machine-lease" && j.persist(j.recovery("")) != nil {
		return "", false
	}
	if cmd.Run() != nil {
		return "", true
	}
	node, err := j.instance(ctx)
	if err != nil || !j.verify(ctx) {
		return "", true
	}
	if node.ID == "" {
		return "absent", true
	}
	if j.baseline != "" && node.ID != j.baseline {
		return "", true
	}
	if j.Action == "machine-lease" {
		r := j.recovery("")
		r.ID = node.ID
		if j.persist(r) != nil || node.State.Status != "running" {
			return "", true
		}
		select {
		case <-time.After(time.Duration(j.Seconds) * time.Second):
		case <-ctx.Done():
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		if !j.verify(cleanup) || j.docker(cleanup, "rm", "--force", "--volumes", node.ID).Run() != nil {
			return "", true
		}
		after, err := j.instance(cleanup)
		if err != nil || after.ID != "" || !j.verify(cleanup) || j.clearRecovery() != nil {
			return "", true
		}
		return "closed", true
	}
	if j.Action == "k3s-start" && j.ClusterProfile != "" {
		if _, err := j.cluster(ctx); err != nil {
			return "", true
		}
	}
	return runtimeState(node.State.Status), true
}
