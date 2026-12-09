package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
)

type containerdStats struct {
	ID       string
	CPUPerc  string
	MemUsage string
}

func (c containerdSource) stats(ctx context.Context, ids []string) (map[string]ContainerSample, error) {
	samples := make(map[string]ContainerSample, len(ids))
	if len(ids) == 0 {
		return samples, nil
	}
	args := append([]string{"stats", "--no-stream", "--no-trunc", "--format=json"}, ids...)
	raw, err := c.guestCommand(ctx, "nerdctl", "", args...)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	reader := json.NewDecoder(bytes.NewReader(raw))
	for {
		var value containerdStats
		err := reader.Decode(&value)
		if errors.Is(err, io.EOF) {
			return samples, nil
		}
		if err != nil || !validLabel.MatchString(value.ID) || len(samples) >= len(ids) {
			return nil, errObservation
		}
		if _, duplicate := samples[value.ID]; duplicate {
			return nil, errObservation
		}
		valueCPU := parseContainerCPUPercent(value.CPUPerc)
		used, _, _ := strings.Cut(value.MemUsage, "/")
		samples[value.ID] = ContainerSample{At: now, CPU: valueCPU, Memory: parseContainerByteSize(used)}
	}
}

func parseContainerCPUPercent(value string) *int64 {
	text, ok := strings.CutSuffix(strings.TrimSpace(value), "%")
	number, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	if !ok || err != nil || math.IsNaN(number) || math.IsInf(number, 0) || number < 0 || number > 1e7 {
		return nil
	}
	milli := int64(math.Round(number * 10))
	return &milli
}

func parseContainerByteSize(text string) *int64 {
	text = strings.TrimSpace(text)
	const numerals = "0123456789."
	index := strings.IndexFunc(text, func(r rune) bool { return !strings.ContainsRune(numerals, r) })
	if index < 1 {
		return nil
	}
	number, err := strconv.ParseFloat(text[:index], 64)
	unit := strings.ToLower(strings.TrimSpace(text[index:]))
	multiplier := map[string]float64{
		"b": 1, "kb": 1e3, "mb": 1e6, "gb": 1e9, "tb": 1e12,
		"kib": 1 << 10, "mib": 1 << 20, "gib": 1 << 30, "tib": 1 << 40,
	}[unit]
	scaled := number * multiplier
	if err != nil || multiplier == 0 || math.IsNaN(scaled) || math.IsInf(scaled, 0) || scaled < 0 || scaled >= 1<<45 {
		return nil
	}
	value := int64(math.Round(scaled))
	return &value
}
