package localruntime

import (
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestProcessStatAndPIDReuse(t *testing.T) {
	const name = "site-worker"
	build := func(start, user int64, rss string) []byte {
		return fmt.Appendf(nil, "19 (%s) S 1 2 3 4 5 6 7 8 9 10 %d 4 0 0 0 0 8 0 %d 100 %s", name, user, start, rss)
	}
	targets := map[string]struct{}{name: {}}
	first, matched := parseProcessStat(build(9, 11, "257"), 19, 4096, targets)
	if !matched || first.PID != 19 || first.Threads != 8 || first.RSSBytes != 257*4096 || first.ticks != 15 {
		t.Fatalf("wrong stat fields: %+v", first)
	}
	second, matched := parseProcessStat(build(9, 61, "257"), 19, 4096, targets)
	if !matched || second.PID == 0 {
		t.Fatal("second sample was not parsed")
	}
	first.at = time.Now()
	second.at = first.at.Add(time.Second)
	if cpu := processCPU(first, second, 100); cpu == nil || *cpu != 500 {
		t.Fatalf("unexpected CPU value: %v", cpu)
	}
	if cpu := processCPU(first, second, 0); cpu != nil {
		t.Fatal("CPU published without a known clock frequency")
	}
	second.StartTicks++
	if cpu := processCPU(first, second, 100); cpu != nil {
		t.Fatal("CPU published after PID identity changed")
	}
	for _, rss := range []string{"-1", "9007199254740991"} {
		if invalid, matched := parseProcessStat(build(9, 11, rss), 19, 4096, targets); !matched || invalid.PID != 0 {
			t.Fatalf("invalid RSS accepted: %q", rss)
		}
	}
	if _, matched := parseProcessStat([]byte(strings.Replace(string(build(9, 11, "1")), name, "app) sensitive", 1)),
		19, 4096, targets); matched {
		t.Fatal("unapproved process name was accepted")
	}
}

func TestProcessRankingAndClockFrequency(t *testing.T) {
	var auxv []byte
	switch strconv.IntSize {
	case 32:
		auxv = binary.NativeEndian.AppendUint32(auxv, 17)
		auxv = binary.NativeEndian.AppendUint32(auxv, 250)
	case 64:
		auxv = binary.NativeEndian.AppendUint64(auxv, 17)
		auxv = binary.NativeEndian.AppendUint64(auxv, 250)
	}
	if processClockTicks(auxv) != 250 || processClockTicks(auxv[:len(auxv)-1]) != 0 {
		t.Fatal("incorrect Linux process tick frequency")
	}
	items := make([]HostProcess, 64)
	for i := range items {
		cpu := int64(i)
		items[i] = HostProcess{PID: int64(i + 1), CPUMilli: &cpu, RSSBytes: int64(64 - i)}
	}
	ranked := keepHostProcesses(items)
	if len(ranked) != 32 || ranked[0].PID != 64 || ranked[15].PID != 49 || ranked[16].PID != 1 || ranked[31].PID != 16 {
		t.Fatalf("ranking did not preserve CPU and RSS leaders: %+v", ranked)
	}
}
