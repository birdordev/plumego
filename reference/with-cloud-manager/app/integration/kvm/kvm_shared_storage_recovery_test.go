//go:build linux || darwin

package kvmtest

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"with-cloud-manager/app/clients/projecthttp"
	kvmapp "with-cloud-manager/app/kvm"
	"with-cloud-manager/internal/kvm"
)

type kvmStorageRecoveryTransport func(*http.Request) (*http.Response, error)

func (f kvmStorageRecoveryTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestAcceptanceKVMSharedStorageRecovery(t *testing.T) {
	db, first, second := prepareKVM(t)
	storage := fixtureSharedStorage
	registerSharedStorageFixture(t, first, storage)
	host := fixtureKVMHost()
	host.SharedStoragePool = storage.ID
	expectKVM(t, kvmRequest(t, first, fixtureKVMAdmin, "POST", fixtureKVMSite+"/hosts", "", "", host), 201, nil)
	server := httptest.NewTLSServer(second)
	defer server.Close()
	base, err := projecthttp.BaseURL(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	target := base.JoinPath(fixtureVMHostPath)
	normal := server.Client().Transport
	probe := fixtureKVMProbe(t, host.UUID, "", 8192)
	setSharedKVMProbe(t, &probe, imageFixtureDir(t), storage, host.StoragePool)
	observe := func(p kvmapp.KVMProbe, transport http.RoundTripper) error {
		var output bytes.Buffer
		return kvmapp.ObserveKVMHost(t.Context(), target, host.ID, "1", fixtureKVMAgent,
			strings.NewReader(`{"vcpu":4,"memory_mib":4096,"disk_mib":4096}`), &output, transport, p)
	}
	readCapacity := func(sequence int64, healthy bool) {
		t.Helper()
		var report kvm.Host
		expectKVM(t, kvmRequest(t, first, fixtureKVMOperator, "GET", fixtureVMHostPath, "", "", nil), 200, &report)
		if report.Sequence != sequence || (report.Capacity != (kvm.Capacity{})) != healthy {
			t.Fatalf("unexpected stored KVM capacity: %+v", report)
		}
	}
	healthy := func(sequence int64) {
		t.Helper()
		if err := observe(probe, normal); err != nil {
			t.Fatal(err)
		}
		readCapacity(sequence, true)
	}
	placement := func(key string, status int) {
		t.Helper()
		input := sharedStoragePlacement(storage.ID, host.ID, 512)
		expectKVM(t, kvmRequest(t, first, fixtureKVMOperator, "POST", fixtureVMPlacementPath, "", key, input), status, nil)
	}
	registered := fixtureSharedStoragePath + "/" + storage.ID
	unavailable := kvmStorageRecoveryTransport(func(request *http.Request) (*http.Response, error) {
		if request.Method == "GET" && request.URL.Path == registered {
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: make(http.Header), Body: http.NoBody}, nil
		}
		return normal.RoundTrip(request)
	})
	t.Run("metadata outage", func(t *testing.T) {
		healthy(1)
		noProbe := probe
		noProbe.Read = func(context.Context, ...string) ([]byte, error) {
			t.Error("local probing continued with unverified storage metadata")
			return nil, errors.New("unexpected local probe")
		}
		status, ok := errors.AsType[*projecthttp.StatusError](observe(noProbe, unavailable))
		if !ok || status.Status != 503 {
			t.Fatalf("expected metadata failure, got %v", status)
		}
		readCapacity(2, false)
		placement("blocked-registry", 409)
		healthy(3)
	})
	t.Run("persistent pool drift", func(t *testing.T) {
		drift := probe
		drift.Read = func(ctx context.Context, args ...string) ([]byte, error) {
			data, err := probe.Read(ctx, args...)
			if err == nil && strings.Join(args, " ") == "pool-dumpxml --pool "+host.StoragePool+" --inactive" {
				return bytes.ReplaceAll(data, []byte(storage.Export), []byte("/kvm/unapproved")), nil
			}
			return data, err
		}
		drift.SharedFreeMiB = func(string) (int64, error) {
			t.Error("filesystem was sampled despite persistent pool drift")
			return 4096, nil
		}
		if err := observe(drift, normal); !errors.Is(err, kvmapp.ErrInvalidKVMObservation) {
			t.Fatalf("unexpected persistent drift result: %v", err)
		}
		readCapacity(4, false)
		placement("blocked-drift", 409)
		healthy(5)
	})
	t.Run("concurrent capacity report", func(t *testing.T) {
		report := fixtureKVMReport()
		report.Sequence = 6
		report.SharedStorage = &kvm.SharedStorageEvidence{ID: storage.ID, SharedStorageSource: storage.SharedStorageSource}
		writes := 0
		race := kvmStorageRecoveryTransport(func(request *http.Request) (*http.Response, error) {
			if request.Method == "PUT" {
				writes++
				if writes == 1 {
					expectKVM(t, kvmRequest(t, first, fixtureKVMAgent, "PUT", fixtureVMHostPath+"/capacity", "", "", report), 200, nil)
				}
			}
			return unavailable.RoundTrip(request)
		})
		status, ok := errors.AsType[*projecthttp.StatusError](observe(probe, race))
		if !ok || status.Status != 503 || writes != 2 {
			t.Fatalf("withdrawal did not settle the race once: %v, %d writes", status, writes)
		}
		readCapacity(7, false)
		expectKVM(t, kvmRequest(t, first, fixtureKVMAgent, "PUT", fixtureVMHostPath+"/capacity", "", "", report), 412, nil)
		placement("blocked-replay", 409)
		healthy(8)
		placement("recovered", 201)
	})
	t.Run("superseded withdrawal", func(t *testing.T) {
		report := fixtureKVMReport()
		report.SharedStorage = &kvm.SharedStorageEvidence{ID: storage.ID, SharedStorageSource: storage.SharedStorageSource}
		writes := 0
		race := kvmStorageRecoveryTransport(func(request *http.Request) (*http.Response, error) {
			if request.Method == "PUT" {
				writes++
				if writes == 1 {
					for _, sequence := range []int64{9, 10} {
						report.Sequence = sequence
						expectKVM(t, kvmRequest(t, first, fixtureKVMAgent, "PUT", fixtureVMHostPath+"/capacity", "", "", report), 200, nil)
					}
				}
			}
			return unavailable.RoundTrip(request)
		})
		if err := observe(probe, race); err == nil || writes != 1 {
			t.Fatalf("older withdrawal retried across newer samples: %v, %d writes", err, writes)
		}
		readCapacity(10, true)
	})
	t.Run("agent stops reporting", func(t *testing.T) {
		if _, err := db.ExecContext(t.Context(), `UPDATE cmp_kvm_hosts SET reported_at=clock_timestamp()-interval '2 minutes'
			WHERE (tenant_id,project_id,site_id,host_id)=('lab','compute','site-a','host-one')`); err != nil {
			t.Fatal(err)
		}
		readCapacity(10, true)
		placement("blocked-expired", 409)
		healthy(11)
	})
}
