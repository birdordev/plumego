package commands

import (
	"errors"
	"net/http"
	"sync/atomic"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

// Verify each response page as it is read online, covering event pages answered by different API replicas.
type releaseRevisionTransport struct {
	next     http.RoundTripper
	expected string
	matched  atomic.Bool
	rejected atomic.Bool
}

func (t *releaseRevisionTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := t.next.RoundTrip(request)
	if err != nil || response.StatusCode != http.StatusOK {
		return response, err
	}
	values := response.Header.Values(models.BuildRevisionHeader)
	if len(values) == 1 && values[0] == t.expected {
		t.matched.Store(true)
		return response, nil
	}
	t.rejected.Store(true)
	if response.Body != nil {
		_ = response.Body.Close()
	}
	return nil, errors.New("release API build revision was not verified")
}

func (t *releaseRevisionTransport) verified() bool {
	return t.matched.Load() && !t.rejected.Load()
}

func releaseWorkerRevisionIssue(policy operationReleasePolicy, c operationReleaseCase, op operations.Operation, dispatches int, revision string) string {
	if !policy.RequireWorkerRevision {
		return ""
	}
	if c.ExpectNoDispatch {
		if dispatches != 0 || op.DispatchReplayed || op.ReplayWorkerRevision != "" || op.ProviderRequestID != "" {
			return "unexpected_operation_dispatch"
		}
		return ""
	}
	if dispatches != 1 || revision != policy.Revision {
		return "dispatch_worker_revision_unverified"
	}
	if (op.DispatchReplayed && (c.Provider != "aws-ec2" || c.Action != "create" || op.ReplayWorkerRevision != policy.Revision)) ||
		(!op.DispatchReplayed && op.ReplayWorkerRevision != "") {
		return "replay_worker_revision_unverified"
	}
	return ""
}
