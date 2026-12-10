package fleet

import (
	"encoding/json"
	"testing"
)

func TestFleetCapacityInitSidecarsAndOverhead(t *testing.T) {
	var pod capacityPod
	const spec = `{"spec":{"containers":[{"resources":{"requests":{"cpu":"250m","memory":"10Mi"}}}],
"initContainers":[{"restartPolicy":"Always","resources":{"requests":{"cpu":"200m"}}},{"resources":{"requests":{"cpu":"500m","memory":"20Mi"}}}],
"overhead":{"cpu":"10m","memory":"1Mi"},"volumes":[{"persistentVolumeClaim":{"claimName":"data"}}]}}`
	if err := json.Unmarshal([]byte(spec), &pod); err != nil {
		t.Fatal(err)
	}
	got := pod.compute(false)
	if got.CPUMilli != 710 || got.MemoryBytes != 21<<20 || !pod.boundedByPlacement() {
		t.Fatalf("unexpected scheduling demand: %+v", got)
	}
	if (ResourceAmount{CPUMilli: 710}).lessEqual(ResourceAmount{CPUMilli: 709}) {
		t.Fatal("deficit treated as headroom")
	}
}
