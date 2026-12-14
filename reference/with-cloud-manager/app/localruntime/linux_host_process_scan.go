package localruntime

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

func validHostProcessNames(names []string) bool {
	if len(names) > maxHostTargets {
		return false
	}
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		if _, exists := seen[name]; exists || !hostProcessName.MatchString(name) {
			return false
		}
		seen[name] = struct{}{}
	}
	return true
}

type processCounter struct {
	HostProcess
	ticks uint64
	at    time.Time
}

type processCounters struct {
	state string
	items map[int64]processCounter
}

func scanLinuxProcesses(ctx context.Context, names map[string]struct{}) processCounters {
	dir, err := os.Open("/proc")
	if err != nil {
		return processCounters{state: "unavailable"}
	}
	sampled := readProcessDirectory(ctx, dir, names)
	if err := dir.Close(); err != nil {
		sampled.state = "partial"
	}
	return sampled
}

func readProcessDirectory(ctx context.Context, dir *os.File, names map[string]struct{}) processCounters {
	const scanLimit = 4096
	result := processCounters{state: "complete", items: make(map[int64]processCounter)}
	ctx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	for scanned := 0; scanned < scanLimit && ctx.Err() == nil; {
		entries, err := dir.Readdirnames(min(128, scanLimit-scanned))
		scanned += len(entries)
		for _, entry := range entries {
			if ctx.Err() != nil {
				result.state = "partial"
				return result
			}
			pid, parseErr := strconv.ParseInt(entry, 10, 32)
			if parseErr != nil || pid <= 0 || entry[0] == '+' {
				continue
			}
			body, readErr := readProcessStat(entry)
			if readErr != nil {
				if !errors.Is(readErr, os.ErrNotExist) {
					result.state = "partial"
				}
				continue
			}
			if value, matched := parseProcessStat(body, pid, int64(os.Getpagesize()), names); matched {
				if value.PID == 0 {
					result.state = "partial"
					continue
				}
				value.at = time.Now()
				result.items[pid] = value
			}
		}
		if errors.Is(err, io.EOF) {
			return result
		}
		if err != nil {
			break
		}
	}
	result.state = "partial"
	return result
}

func readProcessStat(entry string) ([]byte, error) {
	return readProcessFile(entry, "stat")
}

func readProcessFile(entry, name string) ([]byte, error) {
	const maxBytes = 4096
	file, err := os.Open("/proc/" + entry + "/" + name)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err := errors.Join(err, file.Close()); err != nil {
		return nil, err
	}
	if len(body) > maxBytes {
		return nil, errProcSample
	}
	return body, nil
}

// matched 区分未订阅的进程和订阅进程的无效记录。
func parseProcessStat(body []byte, pid, pageSize int64, names map[string]struct{}) (value processCounter, matched bool) {
	line := string(body)
	open, close := strings.IndexByte(line, '('), strings.LastIndexByte(line, ')')
	if open < 2 || close <= open || close+2 >= len(line) || line[open-1] != ' ' || line[close+1] != ' ' {
		return value, false
	}
	name := line[open+1 : close]
	if _, ok := names[name]; !ok {
		return value, false
	}
	actualPID, err := strconv.ParseInt(line[:open-1], 10, 32)
	fields := strings.Fields(line[close+2:])
	if err != nil || actualPID != pid || len(fields) < 22 || pageSize <= 0 {
		return value, true
	}
	user, userErr := strconv.ParseUint(fields[11], 10, 64)
	system, systemErr := strconv.ParseUint(fields[12], 10, 64)
	threads, threadErr := strconv.ParseInt(fields[17], 10, 64)
	start, startErr := strconv.ParseInt(fields[19], 10, 64)
	pages, pageErr := strconv.ParseInt(fields[21], 10, 64)
	if userErr != nil || systemErr != nil || threadErr != nil || startErr != nil || pageErr != nil ||
		user+system < user || pages < 0 || pages > maxHostValue/pageSize {
		return value, true
	}
	process := HostProcess{PID: pid, StartTicks: start, Name: name, State: fields[0], Threads: threads, RSSBytes: pages * pageSize}
	if !process.valid() {
		return value, true
	}
	return processCounter{HostProcess: process, ticks: user + system}, true
}

func processClockTicks(data []byte) uint64 {
	const clockType = 17 // Linux AT_CLKTCK
	word := strconv.IntSize / 8
	read := func(wordBytes []byte) uint64 {
		if word == 4 {
			return uint64(binary.NativeEndian.Uint32(wordBytes))
		}
		return binary.NativeEndian.Uint64(wordBytes)
	}
	for len(data) >= word*2 {
		switch read(data[:word]) {
		case 0:
			return 0
		case clockType:
			ticks := read(data[word : word*2])
			if ticks > 0 && ticks <= 1_000_000 {
				return ticks
			}
			return 0
		}
		data = data[word*2:]
	}
	return 0
}
