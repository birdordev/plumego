package localruntime

import (
	"context"
	"errors"
	"io"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func readHostLoad(body []byte) *HostLoad {
	fields := strings.Fields(string(body))
	if len(fields) < 3 {
		return nil
	}
	var values [3]int64
	for i, field := range fields[:3] {
		value, err := strconv.ParseFloat(field, 64)
		if err != nil || math.IsNaN(value) || value < 0 || value > float64(maxHostValue)/1000 {
			return nil
		}
		values[i] = int64(math.Round(value * 1000))
	}
	return &HostLoad{OneMilli: values[0], FiveMilli: values[1], FifteenMilli: values[2]}
}

func readHostSwap(body []byte) *HostSwap {
	var total, free int64 = -1, -1
	for line := range strings.SplitSeq(string(body), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[2] != "kB" || (fields[0] != "SwapTotal:" && fields[0] != "SwapFree:") {
			continue
		}
		value, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || value < 0 || value > maxHostValue/1024 {
			return nil
		}
		if fields[0] == "SwapTotal:" {
			total = value * 1024
		} else {
			free = value * 1024
		}
	}
	if free < 0 || total < free {
		return nil
	}
	return &HostSwap{UsedBytes: total - free, TotalBytes: total}
}

func readHostServices(ctx context.Context, source linuxHostSource) map[string]string {
	if len(source.Services) == 0 {
		return nil
	}
	result := make(map[string]string, len(source.Services))
	for _, service := range source.Services {
		result[service] = "unknown"
	}
	binary := source.Systemctl
	if binary == "" {
		binary = "/usr/bin/systemctl"
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, append([]string{"--no-pager", "--property=Id,LoadState,ActiveState", "show", "--"}, source.Services...)...)
	cmd.Env = []string{"LANG=C", "PATH=/usr/bin:/bin"}
	stdout, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return result
	}
	const limit = 16 << 10
	body, readErr := io.ReadAll(io.LimitReader(stdout, limit+1))
	if readErr != nil || len(body) > limit {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	var exitErr *exec.ExitError
	if ctx.Err() != nil || readErr != nil || len(body) > limit || (waitErr != nil && !errors.As(waitErr, &exitErr)) {
		return result
	}
	parseHostServices(body, result)
	return result
}

func parseHostServices(body []byte, result map[string]string) {
	for block := range strings.SplitSeq(strings.TrimSpace(string(body)), "\n\n") {
		props := make(map[string]string, 3)
		for line := range strings.SplitSeq(block, "\n") {
			key, value, ok := strings.Cut(line, "=")
			if ok {
				props[key] = value
			}
		}
		name := props["Id"]
		if _, ok := result[name]; !ok {
			continue
		}
		if props["LoadState"] == "not-found" {
			result[name] = "unavailable"
		} else if validServiceState(props["ActiveState"]) {
			result[name] = props["ActiveState"]
		}
	}
}
