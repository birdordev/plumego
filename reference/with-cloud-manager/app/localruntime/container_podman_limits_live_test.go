package localruntime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"testing"
)

// 仅在显式启用的非特权一次性夹具中修改刚创建的容器，恢复后再继续生命周期验收。
func checkLivePodmanLimitDrift(t *testing.T, ctx context.Context, cfg collectorConfig, profile string, start Operation, evidence ContainerLifecycleEvidence) {
	t.Helper()
	p, err := openContainerLifecycle(profile)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	if p.Runtime != "podman" || os.Geteuid() <= 0 || !validSHA(evidence.ContainerID) {
		t.Fatal("expected disposable rootless Podman engine")
	}
	deps, err := p.dependencies(ctx)
	if err != nil {
		t.Fatal(err)
	}
	state, err := p.inspect(ctx, p.Container, deps.NetworkName)
	if err != nil || state.ID != evidence.ContainerID || state.PID <= 0 || state.Status != "running" {
		t.Fatalf("unexpected container: %v", err)
	}
	membership, err := os.ReadFile("/proc/" + strconv.Itoa(state.PID) + "/cgroup")
	if err != nil {
		t.Fatal(err)
	}
	group, ok := podmanProcessCgroup(string(membership), state.ID)
	if !ok {
		t.Fatal("unbound cgroup")
	}
	root, err := os.OpenRoot(podmanCgroupRoot + "/" + group)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	}()
	var cache containerLimitCache
	observe := func(expected *PodmanHierarchyLimits) {
		t.Helper()
		cfg.ContainerLifecycleConsole = true
		cfg.ContainerLifecycles = []string{profile}
		err := cache.collect(ctx, cfg)
		if (err != nil) != (expected == nil) {
			t.Fatalf("采集结果异常 %v", err)
		}
		targets, _, err := containerLifecycleCatalog(cfg)
		if err != nil {
			t.Fatal(err)
		}
		cache.attach(targets)
		if len(targets) != 1 || !targets.valid() {
			t.Fatal("目录无效")
		}
		for _, target := range targets {
			o := target.Observation
			if o == nil || !reflect.DeepEqual(o.Hierarchy, expected) || (o.State == "unavailable") != (expected == nil) {
				t.Fatalf("采样不符 %+v", o)
			}
		}
	}
	check := func() {
		t.Helper()
		info, err := InspectContainerLifecycle(ctx, profile)
		if err != nil || info.VerifiedLimits == nil || *info.VerifiedLimits != p.Limits || info.ManagedContainer == nil || info.ManagedContainer.Container != state.ID {
			t.Fatalf("live quota verification failed: %v", err)
		}
		h := info.HierarchyLimits
		observe(h)
		if h == nil || h.MemoryBytes == nil || h.CPUPeriodUS <= 0 || h.CPUQuotaUS <= 0 {
			t.Fatal("缺少资源层级限制")
		}
		if os.Getenv("CMP_TEST_PODMAN_PARENT_LIMITS") == "1" {
			if !h.CPUConstrained || !h.MemoryConstrained || h.CPUQuotaUS*4 != h.CPUPeriodUS || *h.MemoryBytes != 768<<20 {
				t.Fatalf("上级配额不符 %+v memory=%d", h, *h.MemoryBytes)
			}
			t.Logf("核验父级限制 %d/%d µs，内存 %d 字节", h.CPUQuotaUS, h.CPUPeriodUS, *h.MemoryBytes)
		}
		result, wrote, proof, err := containerLifecycleOperation(ctx, cfg, start, false, nil)
		if err != nil || wrote || result != "running" || proof == nil || *proof != evidence {
			t.Fatalf("restored readback: %v", err)
		}
	}
	check()
	for _, test := range []struct{ name, value string }{
		{"cpu.max", fmt.Sprintf("%d 100000", p.Limits.CPUMillis*50)},
		{"memory.max", strconv.FormatInt(int64(p.Limits.MemoryMiB+1)<<20, 10)},
	} {
		func() {
			original, err := root.ReadFile(test.name)
			if err != nil {
				t.Fatal(err)
			}
			write := func(value string) error {
				file, err := root.OpenFile(test.name, os.O_WRONLY, 0)
				if err != nil {
					return err
				}
				_, err = file.WriteString(value)
				return errors.Join(err, file.Close())
			}
			defer func() {
				if err := write(string(original)); err != nil {
					t.Errorf("restore %s: %v", test.name, err)
				}
			}()
			if err := write(test.value); err != nil {
				t.Fatal(err)
			}
			info, err := InspectContainerLifecycle(ctx, profile)
			observe(nil)
			if !errors.Is(err, ErrConflict) || info.VerifiedLimits != nil {
				t.Fatalf("%s drift accepted: %v", test.name, err)
			}
			result, wrote, proof, err := containerLifecycleOperation(ctx, cfg, start, false, nil)
			if wrote || result != "" || proof != nil || !errors.Is(err, ErrConflict) {
				t.Fatalf("reconciled %s drift: %v", test.name, err)
			}
		}()
		check()
		t.Logf("verified %s drift rejection and recovery", test.name)
	}
}
