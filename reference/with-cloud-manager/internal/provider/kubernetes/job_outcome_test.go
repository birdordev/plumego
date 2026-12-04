package kubernetes

import (
	"encoding/json"
	"strings"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestJobOutcomeProjection(t *testing.T) {
	const owner = `{"apiVersion":"batch/v1","kind":"CronJob","controller":true,"uid":"batch-uid","name":"nightly"}`
	for _, tc := range []struct {
		name, owners, status string
		state                provider.JobState
		code                 provider.JobFailureCode
		finished, attributed bool
	}{
		{"等待失败终态", owner, `{"failed":3,"active":1,"conditions":[{"type":"FailureTarget","status":"True","reason":"BackoffLimitExceeded"}]}`, "", "", false, true},
		{"终态失败", owner, `{"conditions":[{"type":"Failed","status":"True","reason":"BackoffLimitExceeded","message":"private-detail","lastTransitionTime":"2026-11-11T17:03:17+08:00"}]}`, provider.JobFailed, provider.JobBackoffLimit, true, true},
		{"未知原因和缺少时间", owner, `{"conditions":[{"type":"Failed","status":"True","reason":"private-detail"}]}`, provider.JobFailed, provider.JobOtherFailure, false, true},
		{"完成", owner, `{"conditions":[{"type":"Complete","status":"True","lastTransitionTime":"2026-11-11T09:03:17Z"}]}`, provider.JobComplete, "", true, true},
		{"互斥终态冲突", owner, `{"conditions":[{"type":"Complete","status":"True"},{"type":"Failed","status":"True"}]}`, "", "", false, true},
		{"重复条件", owner, `{"conditions":[{"type":"Failed","status":"False"},{"type":"Failed","status":"True"}]}`, "", "", false, true},
		{"不唯一的控制器", owner + "," + owner, `{"conditions":[{"type":"Failed","status":"True","reason":"DeadlineExceeded","lastTransitionTime":"bad"}]}`, provider.JobFailed, provider.JobDeadline, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := `{"metadata":{"uid":"fixture","name":"job","namespace":"allowed","ownerReferences":[` +
				tc.owners + `]},"status":` + tc.status + `}`
			var object workloadObject
			if err := json.Unmarshal([]byte(payload), &object); err != nil {
				t.Fatal(err)
			}
			item := object.workload("Job")
			if item.Job == nil || !item.Valid() || item.Job.State != tc.state || item.Job.FailureCode != tc.code ||
				(item.Job.FinishedAt != nil) != tc.finished || (item.Job.CronJob != nil) != tc.attributed {
				t.Fatalf("Job 投影不符，得到 %+v", item.Job)
			}
			if item.Job.CronJob != nil && (item.Job.CronJob.UID != "batch-uid" || item.Job.CronJob.Name != "nightly") {
				t.Fatal("CronJob 归属信息不符")
			}
			raw, err := json.Marshal(item)
			if err != nil || strings.Contains(string(raw), "private-detail") || (tc.finished && !strings.Contains(string(raw), "2026-11-11T09:03:17Z")) {
				t.Fatalf("投影包含上游原文或时间格式错误，错误 %v", err)
			}
		})
	}
}
