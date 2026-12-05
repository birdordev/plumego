package kubernetes

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestAcceptanceLiveCronJobSuspension(t *testing.T) {
	path := os.Getenv("CLOUD_MANAGER_TEST_CRONJOB_SUSPENSION_FIXTURE")
	if path == "" {
		t.Skip("未配置专用 Kubernetes CronJob 暂停测试夹具")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal("无法读取 CronJob 暂停测试夹具")
	}
	var fixture struct {
		Reader  Config
		Writer  CronJobSuspensionWriter
		Version string
		Target  provider.CronJobSuspensionChange
	}
	if json.Unmarshal(raw, &fixture) != nil {
		t.Fatal("CronJob 暂停测试夹具格式无效")
	}
	client, err := NewCronJobSuspensionClient(fixture.Reader, &fixture.Writer)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.CloseIdleConnections)
	observer, err := NewCronJobSuspensionClient(fixture.Reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(observer.CloseIdleConnections)

	var authorizations int
	dispatch := provider.WorkloadDispatch{KubernetesVersion: fixture.Version,
		BeforeWrite: func(context.Context) error { authorizations++; return nil }}
	change := fixture.Target
	change.Suspended = true
	stale, err := client.PrepareCronJobSuspension(t.Context(), change, "fixture-cronjob-conflict", dispatch)
	if err != nil {
		t.Fatal(err)
	}
	concurrentPatch := fmt.Appendf(nil, `{"metadata":{"annotations":{"cloud-manager.plumego.io/fixture-race":"metadata-update-%d"}}}`, change.Generation)
	response, err := client.writer.sendKubernetesJSON(t.Context(), http.MethodPatch, cronJobObjectPath(change), nil,
		concurrentPatch, mergePatchJSON, http.StatusOK)
	if err != nil {
		t.Fatal(err)
	}
	if err := response.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := stale(t.Context()); !provider.IsFailure(err, provider.PreconditionFailed) {
		t.Fatalf("API Server 未拒绝陈旧的 CronJob 写入: %v", err)
	}
	if state, err := observer.ObserveCronJobSuspension(t.Context(), change, "fixture-cronjob-conflict"); err != nil || state != provider.ActionPending {
		t.Fatalf("竞争的元数据更新改变了调度状态: %q, %v", state, err)
	}

	for _, suspend := range []bool{true, false} {
		operation := "fixture-cronjob-resume"
		if suspend {
			operation = "fixture-cronjob-pause"
		}
		change.Suspended = suspend
		apply, err := client.PrepareCronJobSuspension(t.Context(), change, operation, dispatch)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := apply(t.Context()); err != nil {
			t.Fatal(err)
		}
		state, err := observer.ObserveCronJobSuspension(t.Context(), change, operation)
		if err != nil || state != provider.ActionSucceeded {
			t.Fatalf("独立读身份未看到已派发的 CronJob 变更: %q, %v", state, err)
		}
		change.Generation++
	}
	if authorizations != 3 {
		t.Fatal("每次写入必须进行一次派发前授权")
	}
}
