package localruntime

import (
	"math"
	"strconv"
	"strings"
)

func (t HostTasks) valid() bool {
	return hostValues(t.Runnable, t.Total) && t.Total > 0 && t.Runnable <= t.Total
}

func readHostTasks(body []byte) *HostTasks {
	fields := strings.Fields(string(body))
	if len(fields) < 4 {
		return nil
	}
	runnable, total, found := strings.Cut(fields[3], "/")
	if !found {
		return nil
	}
	r, runErr := strconv.ParseInt(runnable, 10, 64)
	n, totalErr := strconv.ParseInt(total, 10, 64)
	tasks := HostTasks{Runnable: r, Total: n}
	if runErr != nil || totalErr != nil || !tasks.valid() {
		return nil
	}
	return &tasks
}

func validHostPressureResource(resource string) bool {
	return resource == "cpu" || resource == "memory" || resource == "io"
}

func validHostPressure(pressure map[string]HostPressure) bool {
	if len(pressure) > 3 {
		return false
	}
	for resource, sample := range pressure {
		if !validHostPressureResource(resource) || resource == "cpu" && sample.Full != nil ||
			sample.Some == nil && sample.Full == nil || !sample.Some.valid() || !sample.Full.valid() {
			return false
		}
	}
	return true
}

func (w *HostPressureWindows) valid() bool {
	return w == nil || w.TenSecondBPS >= 0 && w.TenSecondBPS <= 10_000 &&
		w.SixtySecondBPS >= 0 && w.SixtySecondBPS <= 10_000 &&
		w.ThreeHundredSecondBPS >= 0 && w.ThreeHundredSecondBPS <= 10_000
}

func readHostPressure() map[string]HostPressure {
	samples := make(map[string]HostPressure)
	for _, resource := range []string{"cpu", "memory", "io"} {
		sample := parseHostPressure(readHostFile("/proc/pressure/"+resource, 1024), resource != "cpu")
		if sample.Some != nil || sample.Full != nil {
			samples[resource] = sample
		}
	}
	return samples
}

func parseHostPressure(body []byte, allowFull bool) HostPressure {
	var sample HostPressure
	for line := range strings.SplitSeq(string(body), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		switch fields[0] {
		case "some":
			sample.Some = parsePressureWindows(fields[1:4])
		case "full":
			if allowFull {
				sample.Full = parsePressureWindows(fields[1:4])
			}
		}
	}
	return sample
}

func parsePressureWindows(fields []string) *HostPressureWindows {
	var values [3]int64
	for i, key := range []string{"avg10=", "avg60=", "avg300="} {
		field, found := strings.CutPrefix(fields[i], key)
		percent, err := strconv.ParseFloat(field, 64)
		if !found || err != nil || math.IsNaN(percent) || percent < 0 || percent > 100 {
			return nil
		}
		values[i] = int64(math.Round(percent * 100))
	}
	return &HostPressureWindows{TenSecondBPS: values[0], SixtySecondBPS: values[1], ThreeHundredSecondBPS: values[2]}
}
