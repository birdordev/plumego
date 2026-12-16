package localruntime

import (
	"encoding/json"
	"testing"
)

func TestContainerResourceLimits(t *testing.T) {
	t.Parallel()
	for _, limits := range []ContainerResourceLimits{
		{CPUMillis: -1}, {CPUMillis: 99}, {CPUMillis: 32001},
		{MemoryMiB: -1}, {MemoryMiB: 63}, {MemoryMiB: 65537},
	} {
		if limits.validFor("docker") {
			t.Fatalf("accepted invalid limits: %+v", limits)
		}
	}
	for _, limits := range []ContainerResourceLimits{
		{}, {CPUMillis: 100}, {MemoryMiB: 64}, {CPUMillis: 32000, MemoryMiB: 65536},
	} {
		if !limits.validFor("docker") || !limits.matchesEngine(limits.engineLimits()) {
			t.Fatalf("failed to round trip limits: %+v", limits)
		}
	}
	if !(ContainerResourceLimits{}).validFor("podman") ||
		(ContainerResourceLimits{CPUMillis: 555}).validFor("podman") ||
		(ContainerResourceLimits{MemoryMiB: 64}).validFor("podman") {
		t.Fatal("limited Podman profiles must fail closed until effective enforcement can be verified")
	}
	p := containerLifecycle{ContainerLifecycleProfile: ContainerLifecycleProfile{
		Limits: ContainerResourceLimits{CPUMillis: 555, MemoryMiB: 64},
	}}
	req, err := p.createRequest(t.Context(), "operation", "none")
	if err != nil {
		t.Fatal(err)
	}
	var input struct{ HostConfig engineResourceLimits }
	decodeErr := json.NewDecoder(req.Body).Decode(&input)
	if err := req.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if decodeErr != nil {
		t.Fatal(decodeErr)
	}
	expected := engineResourceLimits{CpuPeriod: 100000, CpuQuota: 55500, Memory: 64 << 20}
	if input.HostConfig != expected {
		t.Fatalf("unexpected create limits: %+v", input.HostConfig)
	}

	for _, observed := range []engineResourceLimits{
		{}, {CpuPeriod: 100000, CpuQuota: 55499, Memory: 64 << 20},
		{NanoCpus: 555_000_000, Memory: 65 << 20},
	} {
		if p.Limits.matchesEngine(observed) {
			t.Fatalf("accepted mismatched engine readback: %+v", observed)
		}
	}
}
