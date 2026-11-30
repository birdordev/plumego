package commands

import (
	"errors"
	"net/http"
	"sync/atomic"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

// 核对每个成功的读取响应，覆盖不同 API 副本返回的分页和采样。
type releaseRevisionTransport struct {
	next     http.RoundTripper
	expected string
	matched  atomic.Int64
	rejected atomic.Int64
}

func (t *releaseRevisionTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := t.next.RoundTrip(request)
	if err != nil || response == nil || response.StatusCode != http.StatusOK {
		return response, err
	}
	if revision := responseBuildRevision(response.Header); revision != "" && revision == t.expected {
		t.matched.Add(1)
		return response, nil
	}
	t.rejected.Add(1)
	if response.Body != nil {
		_ = response.Body.Close()
	}
	return nil, errors.New("release API build revision was not verified")
}

func (t *releaseRevisionTransport) verified() bool {
	return t.matched.Load() > 0 && !t.hasRejected()
}

func (t *releaseRevisionTransport) hasRejected() bool {
	return t.rejected.Load() > 0
}

func responseBuildRevision(header http.Header) string {
	if values := header.Values(models.BuildRevisionHeader); len(values) == 1 && models.ValidBuildRevision(values[0]) {
		return values[0]
	}
	return ""
}

func releaseOperationDispatchIssue(policy operationReleasePolicy, c operationReleaseCase, op operations.Operation, dispatches int, revision string) string {
	if c.ExpectNoDispatch {
		if dispatches != 0 || op.DispatchReplayed || op.ReplayWorkerRevision != "" || op.ProviderRequestID != "" {
			return "unexpected_operation_dispatch"
		}
		return ""
	}
	if policy.RequireWorkerRevision && (dispatches != 1 || revision != policy.Revision) {
		return "dispatch_worker_revision_unverified"
	}
	if dispatches != 1 {
		if policy.RequireRolloutCoverage && c.ExpectedStatus == "succeeded" && op.RolloutBinding != nil {
			return "rollout_dispatch_unverified"
		}
		if dispatches == 0 {
			return "operation_dispatch_missing"
		}
		return "operation_dispatch_repeated"
	}
	if !op.DispatchReplayed {
		if op.ReplayWorkerRevision != "" {
			return "replay_worker_revision_unverified"
		}
		return ""
	}
	if c.Provider != "aws-ec2" || c.Action != "create" || (policy.RequireWorkerRevision && op.ReplayWorkerRevision != policy.Revision) ||
		(op.ReplayWorkerRevision != "" && !models.ValidBuildRevision(op.ReplayWorkerRevision)) {
		return "replay_worker_revision_unverified"
	}
	return ""
}
