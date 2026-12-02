package cloudtest

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

type nativeCacheBackup struct {
	ID, Marker string
	Created    time.Time
}

var fixtureCacheBackupMarker = regexp.MustCompile(`^cmp-backup-[A-Z2-7]{26}$`)

func writeCacheBackupFixtureJSON(t *testing.T, w http.ResponseWriter, body any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(body); err != nil {
		t.Error(err)
	}
}

func startCacheBackupWorker(t *testing.T, store operations.Store, f *cacheRenameFixture, transport http.RoundTripper, enabled *atomic.Bool) func() {
	t.Helper()
	worker, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- store.RunWorker(worker, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			return connectCacheBackupFixture(ctx, binding, f, transport, enabled.Load(), nil)
		})
	}()
	stop := sync.OnceFunc(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("cache backup worker did not stop")
		}
	})
	t.Cleanup(stop)
	return stop
}

func connectCacheBackupFixture(ctx context.Context, binding identity.CloudAccountBinding, f *cacheRenameFixture,
	transport http.RoundTripper, enabled bool, beforeRead func(context.Context, bool) error) (provider.InstanceOperator, error) {
	cfg := publiccloud.Config{AccountID: f.account, Regions: []string{f.region}, AllowCacheBackup: enabled}
	if f.vendor == provider.HuaweiECS {
		cfg.ProjectID, cfg.IAMToken = fixtureHuaweiProject, fixtureHuaweiIAM
	} else {
		cfg.AccessKeyID, cfg.AccessKeySecret, cfg.SecurityToken = fixtureLaunchKey, fixtureLaunchSecret, fixtureLaunchSession
	}
	client, err := publiccloud.ConnectWithReadBudget(ctx, binding.Provider, cfg, transport, beforeRead)
	if err != nil {
		return nil, err
	}
	if client.Identity() != binding.RemoteIdentity {
		return nil, identity.ErrForbidden
	}
	return client.InstanceOperator(), nil
}
