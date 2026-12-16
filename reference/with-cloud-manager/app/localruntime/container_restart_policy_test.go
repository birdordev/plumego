package localruntime

import "testing"

func TestContainerRestartPolicyContract(t *testing.T) {
	t.Parallel()
	for _, policy := range []ContainerRestartPolicy{
		{Name: "other"}, {MaxRetries: 1}, {Name: "always", MaxRetries: 2},
		{Name: "on-failure", MaxRetries: -1}, {Name: "on-failure", MaxRetries: 101},
	} {
		if policy.valid() {
			t.Fatalf("accepted unsupported restart policy: %+v", policy)
		}
	}
	legacy := ContainerRestartPolicy{}
	if !legacy.valid() || legacy.enginePolicy() != nil {
		t.Fatal("existing profiles must omit the engine policy")
	}
	configured := ContainerRestartPolicy{Name: "on-failure", MaxRetries: 3}
	if !configured.valid() || !configured.matchesEngine(engineRestartPolicy{Name: "on-failure", MaximumRetryCount: 3}) ||
		configured.matchesEngine(engineRestartPolicy{Name: "on-failure", MaximumRetryCount: 4}) ||
		configured.matchesEngine(engineRestartPolicy{Name: "always"}) || configured.matchesEngine(engineRestartPolicy{}) {
		t.Fatal("explicit configuration did not fence divergent engine policies")
	}
	if !(ContainerRestartPolicy{Name: "no"}).matchesEngine(engineRestartPolicy{}) {
		t.Fatal("an engine reporting its default must match a disabled policy")
	}
}
