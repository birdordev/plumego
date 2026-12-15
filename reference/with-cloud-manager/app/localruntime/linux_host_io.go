package localruntime

import (
	"math"
	"strconv"
	"strings"
	"time"
)

type diskCounters struct {
	device                                     string
	read                                       uint64
	write                                      uint64
	readOps, writeOps, readMS, writeMS, busyMS *uint64
}

type interfaceCounters struct {
	ifindex            string
	total              [4]uint64
	rxp, txp, rxe, txe *uint64
}

func readHostCounters(source linuxHostSource) linuxHostCounters {
	at := time.Now()
	var disks map[string]diskCounters
	var interfaces map[string]interfaceCounters
	if len(source.Disks) > 0 {
		disks = parseDiskCounters(readHostFile("/proc/diskstats", 256<<10), source.Disks)
	}
	if len(source.Interfaces) > 0 {
		interfaces = parseInterfaceCounters(readHostFile("/proc/net/dev", 256<<10), source.Interfaces)
		for name, counters := range interfaces {
			index := strings.TrimSpace(string(readHostFile("/sys/class/net/"+name+"/ifindex", 32)))
			if value, err := strconv.ParseUint(index, 10, 32); err != nil || value == 0 {
				delete(interfaces, name)
				continue
			}
			counters.ifindex = index
			interfaces[name] = counters
		}
	}
	return linuxHostCounters{at: at, disks: disks, interfaces: interfaces}
}

func parseDiskCounters(body []byte, targets []string) map[string]diskCounters {
	result := make(map[string]diskCounters, len(targets))
	for line := range strings.SplitSeq(string(body), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 14 || !hasName(targets, fields[2]) {
			continue
		}
		read, readErr := strconv.ParseUint(fields[5], 10, 64)
		write, writeErr := strconv.ParseUint(fields[9], 10, 64)
		if readErr == nil && writeErr == nil {
			result[fields[2]] = diskCounters{device: fields[0] + ":" + fields[1], read: read, write: write,
				readOps: parseHostCounter(fields[3]), writeOps: parseHostCounter(fields[7]),
				readMS: parseHostCounter(fields[6]), writeMS: parseHostCounter(fields[10]), busyMS: parseHostCounter(fields[12])}
		}
	}
	return result
}

func parseInterfaceCounters(body []byte, targets []string) map[string]interfaceCounters {
	result := make(map[string]interfaceCounters, len(targets))
	for line := range strings.SplitSeq(string(body), "\n") {
		name, data, ok := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		if !ok || !hasName(targets, name) {
			continue
		}
		fields := strings.Fields(data)
		if len(fields) != 16 {
			continue
		}
		var sample interfaceCounters
		for i, index := range [...]int{0, 8, 3, 11} {
			value, err := strconv.ParseUint(fields[index], 10, 64)
			if err != nil {
				ok = false
				break
			}
			sample.total[i] = value
		}
		if ok {
			sample.rxp, sample.txp = parseHostCounter(fields[1]), parseHostCounter(fields[9])
			sample.rxe, sample.txe = parseHostCounter(fields[2]), parseHostCounter(fields[10])
			result[name] = sample
		}
	}
	return result
}

func parseHostCounter(raw string) *uint64 {
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return nil
	}
	return &value
}

func optionalHostRate(before, after *uint64, elapsed, scale float64) *int64 {
	if before == nil || after == nil {
		return nil
	}
	value, ok := perSecond(*before, *after, elapsed, scale)
	if !ok {
		return nil
	}
	return &value
}

func diskLatencyUS(beforeOps, afterOps, beforeMS, afterMS *uint64) *int64 {
	if beforeOps == nil || afterOps == nil || beforeMS == nil || afterMS == nil || *afterOps <= *beforeOps || *afterMS < *beforeMS {
		return nil
	}
	value := math.Round(1000 * float64(*afterMS-*beforeMS) / float64(*afterOps-*beforeOps))
	if value > maxHostValue {
		return nil
	}
	latency := int64(value)
	return &latency
}

func perSecond(before, after uint64, elapsed float64, scale float64) (int64, bool) {
	if after < before || elapsed < 0.001 || elapsed > 300 {
		return 0, false
	}
	result := math.Round(float64(after-before) * scale / elapsed)
	if result > maxHostValue {
		return 0, false
	}
	return int64(result), true
}

func diskRates(targets []string, before, after linuxHostCounters) map[string]*HostDiskRate {
	result := make(map[string]*HostDiskRate, len(targets))
	elapsed := after.at.Sub(before.at).Seconds()
	for _, name := range targets {
		result[name] = nil
		first, firstOK := before.disks[name]
		last, lastOK := after.disks[name]
		if !firstOK || !lastOK || first.device != last.device {
			continue
		}
		// Linux 的磁盘统计扇区固定为 512 字节。
		read, readOK := perSecond(first.read, last.read, elapsed, 512)
		write, writeOK := perSecond(first.write, last.write, elapsed, 512)
		if readOK && writeOK {
			busy := optionalHostRate(first.busyMS, last.busyMS, elapsed, 10)
			if busy != nil {
				*busy = min(*busy, 10_000)
			}
			result[name] = &HostDiskRate{ReadBytesPerSecond: read, WriteBytesPerSecond: write,
				ReadOpsPerSecond:  optionalHostRate(first.readOps, last.readOps, elapsed, 1),
				WriteOpsPerSecond: optionalHostRate(first.writeOps, last.writeOps, elapsed, 1),
				ReadLatencyUS:     diskLatencyUS(first.readOps, last.readOps, first.readMS, last.readMS),
				WriteLatencyUS:    diskLatencyUS(first.writeOps, last.writeOps, first.writeMS, last.writeMS), BusyBPS: busy}
		}
	}
	return result
}

func interfaceRates(targets []string, before, after linuxHostCounters) map[string]*HostInterfaceRate {
	result := make(map[string]*HostInterfaceRate, len(targets))
	elapsed := after.at.Sub(before.at).Seconds()
	for _, name := range targets {
		result[name] = nil
		first, firstOK := before.interfaces[name]
		last, lastOK := after.interfaces[name]
		if !firstOK || !lastOK || first.ifindex == "" || first.ifindex != last.ifindex {
			continue
		}
		var rates [4]int64
		valid := true
		for index := range rates {
			value, ok := perSecond(first.total[index], last.total[index], elapsed, 1)
			if !ok {
				valid = false
				break
			}
			rates[index] = value
		}
		if valid {
			result[name] = &HostInterfaceRate{ReceiveBytesPerSecond: rates[0], TransmitBytesPerSecond: rates[1],
				ReceiveDropsPerSecond: rates[2], TransmitDropsPerSecond: rates[3],
				ReceivePacketsPerSecond:  optionalHostRate(first.rxp, last.rxp, elapsed, 1),
				TransmitPacketsPerSecond: optionalHostRate(first.txp, last.txp, elapsed, 1),
				ReceiveErrorsPerSecond:   optionalHostRate(first.rxe, last.rxe, elapsed, 1),
				TransmitErrorsPerSecond:  optionalHostRate(first.txe, last.txe, elapsed, 1)}
		}
	}
	return result
}
