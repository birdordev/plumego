package cloudtest

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

func startSignedOverlapWorkers(t *testing.T, db *sql.DB, scopes []signedOverlapScope, revision string) {
	t.Helper()
	type connection struct {
		profile   string
		transport cloudFixtureTransport
	}
	connections := make(map[string]connection, len(scopes))
	for _, scope := range scopes {
		fixture := scope.fixture
		remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fixture.serve(t, w, r) }))
		t.Cleanup(remote.Close)
		endpoint, err := url.Parse(remote.URL)
		if err != nil {
			t.Fatal(err)
		}
		connections[fixture.provider] = connection{pitrWorkerProfile(t, fixture), cloudFixtureTransport{endpoint, remote.Client().Transport}}
	}
	store, err := cloud.ConfiguredOperationWorkerStore(db, cloud.WorkerConfig{Mode: "dispatch"})
	if err != nil {
		t.Fatal(err)
	}
	store = store.WithDispatchRevision(revision)
	connect := func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
		remote, ok := connections[binding.Provider]
		if !ok {
			return nil, fmt.Errorf("no HTTPS fixture for %q", binding.Provider)
		}
		return cloud.ConnectPublicCloudOperator(ctx, binding, remote.profile, remote.transport)
	}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, len(scopes))
	for range scopes {
		go func() { done <- store.RunWorker(ctx, connect) }()
	}
	t.Cleanup(func() {
		stop()
		timeout := time.NewTimer(8 * time.Second)
		defer timeout.Stop()
		for range scopes {
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("签名验收 Worker 失败: %v", err)
				}
			case <-timeout.C:
				t.Error("签名验收 Worker 未退出")
				return
			}
		}
	})
}
