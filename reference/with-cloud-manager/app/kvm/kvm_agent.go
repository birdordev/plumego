package kvmapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"strconv"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/internal/kvm"
)

type VirshReader func(context.Context, ...string) ([]byte, error)

func ObserveKVMHost(ctx context.Context, target *url.URL, hostID, generation, token string, input io.Reader, output io.Writer, transport http.RoundTripper, probe KVMProbe) error {
	limits, err := readKVMHostLimits(input)
	if err != nil {
		return err
	}
	expected, err := strconv.ParseInt(generation, 10, 64)
	if err != nil || expected < 1 {
		return errors.New("invalid expected KVM agent generation")
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	api := KVMVMAPI{Target: target, Token: token, Transport: transport}
	host, err := readKVMObservationHost(ctx, api, hostID, expected)
	if err != nil {
		return err
	}
	sampling, stopSampling := context.WithTimeout(ctx, 12*time.Second)
	report, sampleErr := probe.hostReport(sampling, api, host, limits)
	stopSampling()
	if sampleErr != nil && host.SharedStoragePool == "" {
		return sampleErr
	}
	return errors.Join(sampleErr, writeKVMCapacityReport(ctx, api, host, report, output))
}

func readKVMObservationHost(ctx context.Context, api KVMVMAPI, id string, generation int64) (kvm.Host, error) {
	var response bytes.Buffer
	plan := projecthttp.Request{Target: api.Target, Method: http.MethodGet, Status: http.StatusOK}
	if err := projecthttp.Run(ctx, plan, api.Token, nil, &response, api.Transport); err != nil {
		return kvm.Host{}, err
	}
	var host kvm.Host
	if json.Unmarshal(response.Bytes(), &host) != nil || host.ID != id ||
		host.Generation != generation || host.Revision < 1 || host.Sequence < 0 || host.Sequence == math.MaxInt64 {
		return kvm.Host{}, errors.New("KVM host or agent generation does not match")
	}
	if host.FenceState != "" {
		return kvm.Host{}, kvm.ErrConflict
	}
	return host, nil
}

func (probe KVMProbe) hostReport(ctx context.Context, api KVMVMAPI, host kvm.Host, limits kvm.Capacity) (kvm.Report, error) {
	report := kvm.Report{UUID: host.UUID, Generation: host.Generation, Sequence: host.Sequence + 1,
		Inventory: &kvm.CapacityInventory{HostRevision: host.Revision, Domains: []string{}}}
	var err error
	probe.shared, err = loadKVMSharedStorage(ctx, api, host)
	if err != nil {
		return report, err
	}
	capacity, sampleErr := probe.capacity(ctx, host, limits)
	if sampleErr != nil {
		return report, sampleErr
	}
	if capacity.VCPU > 0 && capacity.MemoryMiB > 0 && capacity.DiskMiB > 0 {
		domains, ok := probe.CapacityDomains(ctx, host, api.lookupInventory)
		if !ok {
			return report, nil
		}
		report.Inventory.Domains = domains
		if probe.shared.ID != "" {
			report.SharedStorage = &kvm.SharedStorageEvidence{ID: probe.shared.ID, SharedStorageSource: probe.shared.SharedStorageSource}
		}
		if host.Draining && len(domains) == 0 && probe.ReadBootID != nil {
			report.Inventory.BootIDSHA256, err = probe.bootEvidence(ctx, host.UUID)
			if err != nil {
				return report, err
			}
		}
	} else if probe.shared.ID != "" {
		capacity = kvm.Capacity{}
	}
	report.Capacity = capacity
	return report, nil
}

func writeKVMCapacityReport(ctx context.Context, api KVMVMAPI, host kvm.Host, report kvm.Report, output io.Writer) error {
	submit := func() error {
		body, err := json.Marshal(report)
		if err != nil {
			return err
		}
		plan := projecthttp.Request{Target: api.Target.JoinPath("capacity"), Method: http.MethodPut, Status: http.StatusOK, Body: body}
		return projecthttp.Run(ctx, plan, api.Token, nil, output, api.Transport)
	}
	err := submit()
	var status *projecthttp.StatusError
	if host.SharedStoragePool == "" || report.Capacity != (kvm.Capacity{}) ||
		!errors.As(err, &status) || status.Status != http.StatusPreconditionFailed {
		return err
	}
	current, readErr := readKVMObservationHost(ctx, api, host.ID, host.Generation)
	if readErr != nil {
		return errors.Join(err, readErr)
	}
	// 只接替占用了同一上报序号的正值记录，避免旧样本覆盖后续观测。
	if current.UUID != host.UUID || current.Revision != host.Revision || current.SharedStoragePool != host.SharedStoragePool ||
		current.Sequence != report.Sequence || current.Capacity == (kvm.Capacity{}) {
		return err
	}
	report.Sequence = current.Sequence + 1
	return submit()
}

func readKVMHostLimits(input io.Reader) (kvm.Capacity, error) {
	data, err := projecthttp.ReadInput(input, 1024)
	if err != nil {
		return kvm.Capacity{}, err
	}
	var value kvm.Capacity
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&value) != nil || value.VCPU < 1 || value.VCPU > 4096 ||
		value.MemoryMiB < 1 || value.MemoryMiB > 1<<24 || value.DiskMiB < 1 || value.DiskMiB > 1<<40 || value.GPU != 0 {
		return kvm.Capacity{}, errors.New("invalid local KVM allocation limits")
	}
	return value, nil
}

func runLocalVirsh(ctx context.Context, args ...string) ([]byte, error) {
	return invokeLocalVirsh(ctx, append([]string{"--readonly"}, args...)...)
}

func invokeLocalVirsh(ctx context.Context, args ...string) ([]byte, error) {
	return invokeKVMVirsh(ctx, "qemu:///system", args...)
}

func invokeKVMVirsh(ctx context.Context, connection string, args ...string) ([]byte, error) {
	if runtime.GOOS != "linux" {
		return nil, errors.New("local KVM capacity collection requires Linux")
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/virsh", append([]string{"--connect", connection}, args...)...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/bin:/bin"}
	cmd.WaitDelay = time.Second
	var output cappedVirshOutput
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("local libvirt read failed")
	}
	return output.Bytes(), nil
}

type cappedVirshOutput struct{ bytes.Buffer }

func (out *cappedVirshOutput) Write(p []byte) (int, error) {
	if len(p) > 1<<20-out.Len() {
		return 0, errors.New("local libvirt response exceeds size limit")
	}
	return out.Buffer.Write(p)
}
