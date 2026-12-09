package localruntime

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
)

var errProcSample = errors.New("invalid Linux runtime counters")

type procObservation struct {
	cores    int64
	total    uint64
	busy     uint64
	uptime   float64
	memTotal int64
	memFree  int64
	boot     uint64
}

func parseProcObservation(raw []byte) (procObservation, error) {
	var sample procObservation
	lines := bufio.NewScanner(bytes.NewReader(raw))
	if !lines.Scan() {
		return sample, errProcSample
	}
	uptime := strings.Fields(lines.Text())
	if len(uptime) != 2 {
		return sample, errProcSample
	}
	seconds, err := strconv.ParseFloat(uptime[0], 64)
	if err != nil || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 0 || seconds > 1e10 {
		return sample, errProcSample
	}
	sample.uptime = seconds
	fields := make(map[string]bool, 4)
	for lines.Scan() {
		parts := strings.Fields(lines.Text())
		if len(parts) == 0 {
			continue
		}
		key := parts[0]
		switch key {
		case "cpu", "btime", "MemTotal:", "MemAvailable:":
			if fields[key] {
				return sample, errProcSample
			}
			fields[key] = true
		}
		switch key {
		case "cpu":
			if len(parts) < 9 {
				return sample, errProcSample
			}
			for i, text := range parts[1:9] {
				ticks, err := strconv.ParseUint(text, 10, 64)
				if err != nil || ticks > math.MaxUint64-sample.total {
					return sample, errProcSample
				}
				sample.total += ticks
				// 排除 idle、iowait 和虚拟机等待调度的 steal。
				if i != 3 && i != 4 && i != 7 {
					sample.busy += ticks
				}
			}
		case "btime":
			if len(parts) != 2 {
				return sample, errProcSample
			}
			sample.boot, err = strconv.ParseUint(parts[1], 10, 64)
			if err != nil || sample.boot == 0 {
				return sample, errProcSample
			}
		case "MemTotal:", "MemAvailable:":
			if len(parts) != 3 || parts[2] != "kB" {
				return sample, errProcSample
			}
			kb, err := strconv.ParseInt(parts[1], 10, 64)
			if err != nil || kb < 0 || kb >= 1<<43 {
				return sample, errProcSample
			}
			if key == "MemTotal:" {
				sample.memTotal = kb << 10
			} else {
				sample.memFree = kb << 10
			}
		default:
			if suffix, ok := strings.CutPrefix(key, "cpu"); ok {
				if _, err := strconv.ParseUint(suffix, 10, 32); err == nil {
					sample.cores++
				}
			}
		}
	}
	if lines.Err() != nil || len(fields) != 4 || sample.cores < 1 || sample.cores > 100000 ||
		sample.memTotal == 0 || sample.memFree > sample.memTotal {
		return sample, errProcSample
	}
	return sample, nil
}

type procSource func(context.Context) ([]byte, error)

func sampleProcUsage(ctx context.Context, read procSource, kind, source string) (procObservation, *Utilization, error) {
	sample := func() (procObservation, error) {
		data, err := read(ctx)
		if err != nil {
			return procObservation{}, err
		}
		return parseProcObservation(data)
	}
	first, err := sample()
	if err != nil {
		return procObservation{}, nil, err
	}
	delay := time.NewTimer(350 * time.Millisecond)
	defer delay.Stop()
	select {
	case <-delay.C:
	case <-ctx.Done():
		return procObservation{}, nil, ctx.Err()
	}
	second, err := sample()
	if err != nil {
		return procObservation{}, nil, err
	}
	usage, err := procUsage(first, second, time.Now().UTC(), kind, source)
	return second, usage, err
}

func procUsage(first, second procObservation, at time.Time, kind, source string) (*Utilization, error) {
	elapsed := second.uptime - first.uptime
	if first.boot != second.boot || first.cores != second.cores || second.total <= first.total ||
		second.busy < first.busy || elapsed < 0.001 || elapsed > 300 {
		return nil, errProcSample
	}
	deltaBusy, deltaTotal := second.busy-first.busy, second.total-first.total
	if deltaBusy > deltaTotal {
		return nil, errProcSample
	}
	usage := &Utilization{Source: source, MeasuredAt: at, WindowMS: int64(math.Round(elapsed * 1000)),
		CPUMilli:    int64(math.Round(float64(deltaBusy) / float64(deltaTotal) * float64(second.cores) * 1000)),
		MemoryBytes: second.memTotal - second.memFree}
	if !usage.ValidFor(kind) {
		return nil, errProcSample
	}
	return usage, nil
}

func appendProcFile(dst io.Writer, file io.Reader) error {
	const capBytes = 128 << 10
	n, err := io.Copy(dst, io.LimitReader(file, capBytes+1))
	if err != nil || n > capBytes {
		return errProcSample
	}
	return nil
}
