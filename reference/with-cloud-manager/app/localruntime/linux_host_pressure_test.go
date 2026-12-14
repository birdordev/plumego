package localruntime

import "testing"

func TestHostPressurePreservesZeroAndMissingSamples(t *testing.T) {
	const raw = "some avg10=12.34 avg60=0.00 avg300=100.00 total=42\nfull avg10=0.01 avg60=0.02 avg300=0.03 total=5\n"
	memory := parseHostPressure([]byte(raw), true)
	if memory.Some == nil || *memory.Some != (HostPressureWindows{TenSecondBPS: 1234, ThreeHundredSecondBPS: 10_000}) ||
		memory.Full == nil || *memory.Full != (HostPressureWindows{TenSecondBPS: 1, SixtySecondBPS: 2, ThreeHundredSecondBPS: 3}) {
		t.Fatalf("unexpected pressure values: %+v", memory)
	}
	if cpu := parseHostPressure([]byte(raw), false); cpu.Some == nil || cpu.Full != nil {
		t.Fatalf("invalid system CPU pressure: %+v", cpu)
	}
	for _, value := range []string{"", "NaN", "-1", "Inf", "100.01"} {
		raw := "some avg10=" + value + " avg60=0.00 avg300=0.00 total=0"
		if sample := parseHostPressure([]byte(raw), true); sample.Some != nil || sample.Full != nil {
			t.Fatalf("invalid percentage %q accepted", value)
		}
	}
	if validHostPressure(map[string]HostPressure{"cpu": memory}) ||
		validHostPressure(map[string]HostPressure{"gpu": {Some: memory.Some}}) ||
		validHostPressure(map[string]HostPressure{"io": {Some: &HostPressureWindows{SixtySecondBPS: 10_001}}}) {
		t.Fatal("accepted an invalid pressure report")
	}
}

func TestHostTaskCounts(t *testing.T) {
	if tasks := readHostTasks([]byte("0.45 0.55 0.77 2/123 456\n")); tasks == nil || *tasks != (HostTasks{Runnable: 2, Total: 123}) {
		t.Fatalf("unexpected task counts: %+v", tasks)
	}
	for _, field := range []string{"", "1", "/8", "0/0", "-1/8", "8/2", "0/9007199254740992"} {
		if tasks := readHostTasks([]byte("0 0 0 " + field)); tasks != nil {
			t.Fatalf("accepted invalid task counts %q", field)
		}
	}
}
