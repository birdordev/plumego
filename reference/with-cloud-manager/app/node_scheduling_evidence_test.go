package app

import (
	"strings"
	"testing"
)

func TestNodeRecoveryWorkloadInput(t *testing.T) {
	const target = `{"uid":"workload-uid","namespace":"app","kind":"Deployment","name":"api","replicas":2}`
	valid := `{"workloads":[` + target + `]}`
	for _, raw := range []string{valid, `{}`, `{"workloads":null}`, `{"workloads":[]}`, `{"workloads":[` + target + `,` + target + `]}`,
		strings.Replace(valid, `"replicas":2`, `"replicas":2,"replicas":1`, 1),
		strings.Replace(valid, `"replicas":2`, `"replicas":0`, 1), valid + `{}`, valid + strings.Repeat(" ", 16<<10)} {
		workloads, err := readNodeRecoveryWorkloads(strings.NewReader(raw))
		if raw == valid {
			if err != nil || len(workloads) != 1 || workloads[0].UID != "workload-uid" || workloads[0].Replicas != 2 {
				t.Fatalf("valid workload input was rejected: %+v %v", workloads, err)
			}
		} else if err == nil {
			t.Fatal("invalid workload input was accepted")
		}
	}
	args := []string{"verify-node-scheduling", "lab", "development", "operation"}
	if !ValidCommand(args) || !ValidCommand(append(args, "--workloads-stdin")) || ValidCommand(append(args, "--unrecognized")) {
		t.Fatal("node scheduling evidence command did not validate its optional input flag")
	}
}
