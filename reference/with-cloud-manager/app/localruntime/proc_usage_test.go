package localruntime

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestProcUsageAcrossLinuxCounters(t *testing.T) {
	template := `%s 60.11
cpu %s 0 %s %s %s 1 1 %s 200 100
cpu0 1 2 3 4 5 6 7 8 9 10
cpu1 1 2 3 4 5 6 7 8 9 10
btime %s
MemTotal: 2048 kB
MemAvailable: 512 kB
`
	first, err := parseProcObservation(fmt.Appendf(nil, template, "100.50", "200", "100", "500", "10", "4", "1000"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := parseProcObservation(fmt.Appendf(nil, template, "101.00", "210", "105", "510", "15", "9", "1000"))
	if err != nil {
		t.Fatal(err)
	}
	usage, err := procUsage(first, second, time.Now(), "linux-host", "linux-proc")
	if err != nil || usage.WindowMS != 500 || usage.CPUMilli != 857 || usage.MemoryBytes != 1536*1024 {
		t.Fatalf("unexpected Linux utilization: %+v %v", usage, err)
	}
	second.boot++
	if _, err := procUsage(first, second, time.Now(), "linux-host", "linux-proc"); err == nil {
		t.Fatal("counters from different boots were combined")
	}
	if _, err := parseProcObservation(fmt.Appendf(nil, template, "NaN", "200", "100", "500", "10", "4", "1000")); err == nil {
		t.Fatal("invalid uptime was accepted")
	}
}

func TestLiveColimaGuestMetrics(t *testing.T) {
	binary := os.Getenv("CMP_TEST_COLIMA_BINARY")
	name := os.Getenv("CMP_TEST_COLIMA_PROFILE")
	if binary == "" || name == "" {
		t.Skip("requires an explicitly selected running Colima profile")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	items, err := collectVMs(ctx, vmSource{Binary: binary, Names: []string{name}, CollectGuestStats: true}, "colima-profile")
	if err != nil || len(items) != 1 || items[0].State != "running" || items[0].Utilization == nil ||
		!items[0].Utilization.ValidFor("colima-profile") || items[0].Utilization.MemoryBytes <= 0 {
		t.Fatalf("failed to read the Colima guest counters: %+v %v", items, err)
	}
}
