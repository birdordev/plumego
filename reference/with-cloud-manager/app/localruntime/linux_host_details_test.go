package localruntime

import (
	"testing"
	"time"
)

func TestLinuxHostRateCountersAndMissingDevices(t *testing.T) {
	targets := []string{"vda", "lost"}
	start := time.Now()
	first := linuxHostCounters{at: start, disks: parseDiskCounters(
		[]byte("253 0 vda 20 0 100 12 30 0 200 20 0 100 0\n"), targets)}
	second := linuxHostCounters{at: start.Add(2 * time.Second), disks: parseDiskCounters(
		[]byte("253 0 vda 24 0 108 26 36 0 240 50 0 600 0\n"), targets)}
	disks := diskRates(targets, first, second)
	if rate := disks["vda"]; rate == nil || rate.ReadBytesPerSecond != 2048 || rate.WriteBytesPerSecond != 10240 {
		t.Fatalf("disk sector conversion failed: %+v", rate)
	}
	if value, present := disks["lost"]; !present || value != nil {
		t.Fatalf("missing disk should not be reported as zero: %+v", disks)
	}
	disk := disks["vda"]
	assertSampleCounter(t, disk.ReadOpsPerSecond, 2)
	assertSampleCounter(t, disk.WriteOpsPerSecond, 3)
	assertSampleCounter(t, disk.ReadLatencyUS, 3500)
	assertSampleCounter(t, disk.WriteLatencyUS, 5000)
	assertSampleCounter(t, disk.BusyBPS, 2500)
	reset := second
	reset.disks = parseDiskCounters([]byte("253 0 vda 24 0 108 0 36 0 240 50 0 20 0\n"), targets)
	if value := diskRates(targets, first, reset)["vda"]; value == nil || value.BusyBPS != nil || value.ReadLatencyUS != nil {
		t.Fatalf("reset optional counters became a reading: %+v", value)
	}
	idle := second
	idle.disks = first.disks
	if value := diskRates(targets, first, idle)["vda"]; value == nil || value.ReadLatencyUS != nil || value.WriteLatencyUS != nil {
		t.Fatalf("idle latency was reported: %+v", value)
	} else {
		assertSampleCounter(t, value.ReadOpsPerSecond, 0)
		assertSampleCounter(t, value.BusyBPS, 0)
	}

	fields := parseInterfaceCounters([]byte("eth0: 80 10 4 6 0 0 0 0 320 13 0 12 0 0 0 0\n"), []string{"eth0"})
	first.interfaces = map[string]interfaceCounters{"eth0": {ifindex: "5", total: [4]uint64{40, 220, 2, 2},
		rxp: parseHostCounter("2"), txp: parseHostCounter("3"), rxe: parseHostCounter("0"), txe: parseHostCounter("0")}}
	net := fields["eth0"]
	net.ifindex = "5"
	fields["eth0"] = net
	second.interfaces = fields
	interfaces := interfaceRates([]string{"eth0"}, first, second)
	if rate := interfaces["eth0"]; rate == nil || rate.ReceiveBytesPerSecond != 20 || rate.TransmitBytesPerSecond != 50 ||
		rate.ReceiveDropsPerSecond != 2 || rate.TransmitDropsPerSecond != 5 {
		t.Fatalf("network rate conversion failed: %+v", rate)
	}
	link := interfaces["eth0"]
	assertSampleCounter(t, link.ReceivePacketsPerSecond, 4)
	assertSampleCounter(t, link.TransmitPacketsPerSecond, 5)
	assertSampleCounter(t, link.ReceiveErrorsPerSecond, 2)
	assertSampleCounter(t, link.TransmitErrorsPerSecond, 0)
	net.ifindex = "6"
	second.interfaces["eth0"] = net
	if interfaceRates([]string{"eth0"}, first, second)["eth0"] != nil || len(parseDiskCounters([]byte("253 0 vda"), targets)) != 0 {
		t.Fatal("replaced or malformed devices produced an observation")
	}
}

func assertSampleCounter(t *testing.T, value *int64, expected int64) {
	t.Helper()
	if value == nil {
		t.Fatalf("sample is missing, want %d", expected)
	}
	if *value != expected {
		t.Fatalf("unexpected sample %d, want %d", *value, expected)
	}
}

func TestLinuxHostGaugesAndMountSelection(t *testing.T) {
	if actual := readHostLoad([]byte("0.42 1.23 2.34 4/123 456\n")); actual == nil || actual.FiveMilli != 1230 {
		t.Fatalf("load average not decoded: %+v", actual)
	}
	if actual := readHostSwap([]byte("SwapTotal:    2048 kB\nSwapFree:   512 kB\n")); actual == nil || actual.UsedBytes != 1536*1024 {
		t.Fatalf("swap usage not decoded: %+v", actual)
	}
	body := []byte("92 24 0:9 / /data\\040archive rw - ext4 /dev/vdb rw\n93 24 0:9 / /outside rw - ext4 /dev/vdb rw\n")
	got := mountBindings(body, []linuxMount{{Name: "data", Path: "/data archive"}})
	if len(got) != 1 || got["/data archive"].id != "92" {
		t.Fatalf("selected mount could not be decoded: %+v", got)
	}
}
