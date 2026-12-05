package kubernetes

import (
	"net/http"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestCronJobDetailsBackfillAtCheckpoint(t *testing.T) {
	for _, tc := range []struct {
		name    string
		expired bool
	}{
		{"原游标分页补齐", false},
		{"过期后重新列举", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lists atomic.Int32
			cfg := fixtureConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				q := r.URL.Query()
				wantVersion := "7"
				if tc.expired {
					wantVersion = "10"
				}
				if q.Get("watch") == "true" {
					if got := q.Get("resourceVersion"); got != wantVersion {
						t.Errorf("订阅游标为 %q，预期 %q", got, wantVersion)
					}
					if !tc.expired {
						writeWatchFixture(t, w, map[string]any{"type": "DELETED", "object": map[string]any{
							"kind": "Job", "apiVersion": "batch/v1",
							"metadata": map[string]string{"name": "short", "uid": "short-uid", "namespace": "work", "resourceVersion": "8"},
						}})
					}
					return
				}
				if lists.Add(1) == 1 {
					if q.Get("resourceVersion") != "7" || q.Get("resourceVersionMatch") != "Exact" {
						t.Error("回填必须使用原资源版本")
					}
					if tc.expired {
						w.WriteHeader(http.StatusGone)
						return
					}
					writeWatchFixture(t, w, map[string]any{"kind": "JobList", "apiVersion": "batch/v1",
						"metadata": map[string]string{"resourceVersion": "7", "continue": "more"}, "items": []any{},
					})
					return
				}
				if q.Has("resourceVersion") || q.Has("resourceVersionMatch") || (!tc.expired && q.Get("continue") != "more") {
					t.Error("后续清单请求使用了无效的游标参数")
				}
				items := []any{}
				if !tc.expired {
					items = append(items, map[string]any{"metadata": map[string]string{"name": "short", "uid": "short-uid", "namespace": "work"},
						"status": map[string]any{"conditions": []map[string]string{{
							"type": "Failed", "status": "True", "lastTransitionTime": "2026-12-04T10:30:00Z",
						}}},
					})
				}
				writeWatchFixture(t, w, map[string]any{"kind": "JobList", "apiVersion": "batch/v1",
					"metadata": map[string]string{"resourceVersion": wantVersion}, "items": items,
				})
			}))
			client, err := NewClient(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer client.CloseIdleConnections()
			source := workloadSource{namespace: "work", collection: collection{"batch/v1", "jobs", "Job"}}
			result, err := client.observeSource(t.Context(), source, collectionSnapshot{version: "7"}, newObservationBudget())
			if err != nil || !result.cronDetails || len(result.items) != 0 || lists.Load() != 2 {
				t.Fatalf("旧游标回填结果不符，结果 %+v，错误 %v", result, err)
			}
			if !tc.expired && (result.version != "8" || result.jobFailures["short-uid"].Code != provider.JobOtherFailure) {
				t.Fatal("原游标上的 Job 失败及删除事件未保留")
			}
		})
	}
}

func TestCronJobGenerationBackfillsExistingDetails(t *testing.T) {
	var lists, watches atomic.Int32
	cfg := fixtureConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		q := r.URL.Query()
		if q.Get("watch") == "true" {
			watches.Add(1)
			if q.Get("resourceVersion") != "7" {
				t.Error("expected the watch to keep the approved checkpoint")
			}
			return
		}
		lists.Add(1)
		if q.Get("resourceVersion") != "7" || q.Get("resourceVersionMatch") != "Exact" {
			t.Error("generation backfill discarded the existing checkpoint")
		}
		writeWatchFixture(t, w, map[string]any{"kind": "CronJobList", "apiVersion": "batch/v1",
			"metadata": map[string]string{"resourceVersion": "7"}, "items": []any{
				map[string]any{"metadata": map[string]any{"name": "reports", "uid": "cron-uid", "namespace": "work", "generation": 5},
					"spec": map[string]string{"schedule": "0 0 * * *"}},
			},
		})
	}))
	client, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.CloseIdleConnections)
	source := workloadSource{namespace: "work", collection: collection{"batch/v1", "cronjobs", "CronJob"}}
	initial := collectionSnapshot{version: "7", cronDetails: true, items: []provider.ClusterWorkload{
		{Kind: "CronJob", Name: "reports", UID: "cron-uid", Namespace: "work", CronJob: &provider.ClusterCronJob{Schedule: "0 0 * * *"}},
	}}
	updated, err := client.observeSource(t.Context(), source, initial, newObservationBudget())
	if err != nil || len(updated.items) != 1 || updated.items[0].Generation != 5 || lists.Load() != 1 || watches.Load() != 1 {
		t.Fatalf("generation backfill = %+v, %v; lists=%d, watches=%d", updated, err, lists.Load(), watches.Load())
	}
}
