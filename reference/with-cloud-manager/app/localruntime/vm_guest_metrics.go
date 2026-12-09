package localruntime

import (
	"context"
	"os/exec"
	"time"
)

func vmGuestMetrics(ctx context.Context, source vmSource, kind string, items []Resource) {
	if !source.CollectGuestStats {
		return
	}
	running := 0
	for _, item := range items {
		if item.State == "running" {
			running++
		}
	}
	if running > 4 {
		return
	}
	sampling, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	for index := range items {
		item := &items[index]
		if item.State != "running" {
			continue
		}
		_, usage, err := sampleProcUsage(sampling, func(ctx context.Context) ([]byte, error) {
			return readVMProc(ctx, source, kind, item.Name)
		}, kind, "vm-guest")
		if err == nil {
			item.Utilization = usage
		}
	}
}

func readVMProc(ctx context.Context, source vmSource, kind, name string) ([]byte, error) {
	if !hasName(source.Names, name) {
		return nil, errObservation
	}
	args := []string{"ssh", "--profile", name, "--"}
	if kind == "lima-vm" {
		args = []string{"shell", "--tty=false", "--start=false", name}
	}
	args = append(args, "cat", "/proc/uptime", "/proc/stat", "/proc/meminfo")
	env, err := vmCommandEnv(source, kind)
	if err != nil {
		return nil, errObservation
	}
	cmd := exec.CommandContext(ctx, source.Binary, args...)
	cmd.Env = env
	cmd.WaitDelay = time.Second
	out := limitedOutput{left: 128 << 10}
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, errObservation
	}
	return out.Bytes(), nil
}
