package kubernetes

import (
	"encoding/json"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestDeploymentRolloutProjection(t *testing.T) {
	for _, tc := range []struct {
		name, spec, status string
		want               provider.WorkloadRolloutState
	}{
		{"明确超时", `{"replicas":1}`, `{"observedGeneration":2,"conditions":[{"type":"Progressing","status":"False","reason":"ProgressDeadlineExceeded","message":"private fixture detail"}]}`, provider.WorkloadRolloutDeadlineExceeded},
		{"旧代次", `{"replicas":1}`, `{"observedGeneration":1,"conditions":[{"type":"Progressing","status":"False","reason":"ProgressDeadlineExceeded"}]}`, ""},
		{"暂停", `{"replicas":1,"paused":true}`, `{"observedGeneration":2,"conditions":[{"type":"Progressing","status":"False","reason":"ProgressDeadlineExceeded"}]}`, ""},
		{"发布完成", `{"replicas":1}`, `{"observedGeneration":2,"replicas":1,"updatedReplicas":1,"availableReplicas":1,"conditions":[{"type":"Progressing","status":"True","reason":"NewReplicaSetAvailable"}]}`, provider.WorkloadRolloutComplete},
		{"仍有旧副本", `{"replicas":1}`, `{"observedGeneration":2,"replicas":2,"updatedReplicas":1,"availableReplicas":1,"conditions":[{"type":"Progressing","status":"True","reason":"NewReplicaSetAvailable"}]}`, ""},
		{"可用副本不足", `{"replicas":1}`, `{"observedGeneration":2,"replicas":1,"updatedReplicas":1,"conditions":[{"type":"Progressing","status":"True","reason":"NewReplicaSetAvailable"}]}`, ""},
		{"条件重复", `{"replicas":1}`, `{"observedGeneration":2,"conditions":[{"type":"Progressing","status":"False","reason":"ProgressDeadlineExceeded"},{"type":"Progressing","status":"True","reason":"ReplicaSetUpdated"}]}`, ""},
		{"缩至零", `{"replicas":0}`, `{"observedGeneration":2}`, provider.WorkloadRolloutScaledToZero},
		{"仍在缩容", `{"replicas":0}`, `{"observedGeneration":2,"replicas":1}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := `{"metadata":{"uid":"fixture","name":"web","namespace":"allowed","generation":2},"spec":` + tc.spec + `,"status":` + tc.status + `}`
			var object workloadObject
			if err := json.Unmarshal([]byte(payload), &object); err != nil {
				t.Fatal(err)
			}
			if got := object.workload("Deployment"); got.RolloutState != tc.want || !got.Valid() {
				t.Fatalf("Deployment 发布投影不符，得到 %q，预期 %q", got.RolloutState, tc.want)
			}
			if got := object.workload("StatefulSet"); got.RolloutState != "" {
				t.Fatal("StatefulSet 应保留自身状态契约")
			}
		})
	}
}
