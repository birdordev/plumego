package localruntime

import (
	"testing"
	"time"
)

func TestLinuxHostRateCountersAndMissingDevices(t *testing.T) {
	targets := []string{"vda", "lost"}
	start := time.Now()
	first := linuxHostCounters{at: start, disks: parseDiskCounters(
		[]byte("253 0 vda 20 0 100 0 30 0 200 0 0 0 0\n"), targets)}
	second := linuxHostCounters{at: start.Add(2 * time.Second), disks: parseDiskCounters(
		[]byte("253 0 vda 24 0 108 0 36 0 240 0 0 0 0\n"), targets)}
	disks := diskRates(targets, first, second)
	if rate := disks["vda"]; rate == nil || rate.ReadBytesPerSecond != 2048 || rate.WriteBytesPerSecond != 10240 {
		t.Fatalf("disk sector conversion failed: %+v", rate)
	}
	if value, present := disks["lost"]; !present || value != nil {
		t.Fatalf("missing disk should not be reported as zero: %+v", disks)
	}

	fields := parseInterfaceCounters([]byte("eth0: 80 2 0 6 0 0 0 0 320 3 0 12 0 0 0 0\n"), []string{"eth0"})
	first.interfaces = map[string]interfaceCounters{"eth0": {ifindex: "5", total: [4]uint64{40, 220, 2, 2}}}
	net := fields["eth0"]
	net.ifindex = "5"
	fields["eth0"] = net
	second.interfaces = fields
	interfaces := interfaceRates([]string{"eth0"}, first, second)
	if rate := interfaces["eth0"]; rate == nil || rate.ReceiveBytesPerSecond != 20 || rate.TransmitBytesPerSecond != 50 ||
		rate.ReceiveDropsPerSecond != 2 || rate.TransmitDropsPerSecond != 5 {
		t.Fatalf("network rate conversion failed: %+v", rate)
	}
	net.ifindex = "6"
	second.interfaces["eth0"] = net
	if interfaceRates([]string{"eth0"}, first, second)["eth0"] != nil || len(parseDiskCounters([]byte("253 0 vda"), targets)) != 0 {
		t.Fatal("replaced or malformed devices produced an observation")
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
