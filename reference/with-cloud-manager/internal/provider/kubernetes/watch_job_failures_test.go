package kubernetes

import (
	"net/http"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestWatchKeepsDisappearedJobFailureAcrossRelist(t *testing.T) {
	for _, tc := range []struct {
		name    string
		expired bool
	}{
		{"同一轮内删除", false},
		{"失败证据到达后游标过期", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var jobLists atomic.Int32
			fixture := &subscriptionFixture{}
			cfg := fixtureConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/apis/batch/v1/namespaces/work/jobs" {
					fixture.serve(t, w, r)
					return
				}
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+testToken {
					t.Error("收到意外的 Job 订阅请求")
					w.WriteHeader(http.StatusForbidden)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Query().Get("watch") != "true" {
					version := "1"
					if jobLists.Add(1) > 1 {
						version = "10"
					}
					writeWatchFixture(t, w, map[string]any{
						"kind": "JobList", "apiVersion": "batch/v1", "metadata": map[string]string{"resourceVersion": version}, "items": []any{},
					})
					return
				}
				if r.URL.Query().Get("resourceVersion") != "1" {
					return
				}
				send := func(event, version string, status map[string]any) {
					writeWatchFixture(t, w, map[string]any{"type": event, "object": map[string]any{
						"kind": "Job", "apiVersion": "batch/v1",
						"metadata": map[string]string{"name": "ephemeral", "namespace": "work", "uid": "ephemeral-uid", "resourceVersion": version},
						"status":   status,
					}})
				}
				send("ADDED", "2", nil)
				send("MODIFIED", "3", map[string]any{"conditions": []map[string]string{{
					"type": "Failed", "status": "True", "reason": "DeadlineExceeded", "lastTransitionTime": "2026-11-11T09:03:17Z",
				}}})
				send("DELETED", "4", nil)
				if tc.expired {
					writeWatchFixture(t, w, map[string]any{"type": "ERROR", "object": map[string]any{"kind": "Status", "code": 410}})
				}
			}))
			client, err := NewClient(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer client.CloseIdleConnections()
			got, err := client.ObserveWorkloads(t.Context(), provider.WorkloadObservation{})
			failures := got.DisappearedJobFailures
			if err != nil || len(failures) != 1 || failures[0].UID != "ephemeral-uid" ||
				failures[0].Code != provider.JobDeadline || !failures[0].Valid() {
				t.Fatalf("已删除 Job 的失败证据不符，结果 %+v，错误 %v", failures, err)
			}
			for _, item := range got.Items {
				if item.UID == "ephemeral-uid" {
					t.Fatal("已删除 Job 被保留为在线资产")
				}
			}
			wantLists := int32(1)
			if tc.expired {
				wantLists++
			}
			if jobLists.Load() != wantLists {
				t.Fatalf("Job 重列举次数不符，得到 %d，预期 %d", jobLists.Load(), wantLists)
			}
		})
	}
}
