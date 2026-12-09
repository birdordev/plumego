package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"strings"
	"time"
)

var errObservation = errors.New("local runtime observation could not be completed")

type vmObservation struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Runtime string `json:"runtime"`
	CPUs    int64  `json:"cpus"`
	Memory  int64  `json:"memory"`
	Disk    int64  `json:"disk"`
}

func collectVMs(ctx context.Context, config vmSource, kind string) ([]Resource, error) {
	args := []string{"list", "--json"}
	if kind == "lima-vm" {
		args = []string{"list", "--format", "json"}
	}
	env, err := vmCommandEnv(config, kind)
	if err != nil {
		return nil, errObservation
	}
	cmd := exec.CommandContext(ctx, config.Binary, args...)
	cmd.Env = env
	cmd.WaitDelay = time.Second
	output := limitedOutput{left: 512 << 10}
	cmd.Stdout = &output
	if cmd.Run() != nil {
		return nil, errObservation
	}
	items, err := parseVMs(output.Bytes(), config, kind)
	if err != nil {
		return nil, err
	}
	vmGuestMetrics(ctx, config, kind, items)
	return items, nil
}

type limitedOutput struct {
	bytes.Buffer
	left int
}

func (out *limitedOutput) Write(data []byte) (int, error) {
	if len(data) > out.left {
		return 0, errObservation
	}
	out.left -= len(data)
	return out.Buffer.Write(data)
}

func parseVMs(data []byte, config vmSource, kind string) ([]Resource, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	result := make([]Resource, 0, len(config.Names))
	seen := make(map[string]bool, len(config.Names))
	for {
		var vm vmObservation
		err := decoder.Decode(&vm)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errObservation
		}
		if !hasName(config.Names, vm.Name) {
			continue
		}
		if seen[vm.Name] || vm.Status == "" {
			return nil, errObservation
		}
		item := Resource{ID: kind + ":" + vm.Name, Kind: kind, Name: vm.Name, State: runtimeState(vm.Status),
			Runtime: vm.Runtime, CPU: vm.CPUs, MemoryBytes: vm.Memory, DiskBytes: vm.Disk}
		if !item.valid() {
			return nil, errObservation
		}
		result = append(result, item)
		seen[vm.Name] = true
	}
	if len(result) != len(config.Names) {
		return nil, errObservation
	}
	return result, nil
}

func runtimeState(status string) string {
	switch strings.ToLower(status) {
	case "running":
		return "running"
	case "exited", "stopped", "created":
		return "stopped"
	case "degraded", "broken", "dead", "restarting", "paused":
		return "degraded"
	default:
		return "unknown"
	}
}
