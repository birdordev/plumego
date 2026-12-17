package localruntime

import (
	"errors"
	"strings"
	"testing"
	"testing/fstest"
)

func TestPodmanProcessCgroupBindsContainer(t *testing.T) {
	t.Parallel()
	id := strings.Repeat("a", 64)
	for _, group := range []string{"libpod_parent/libpod-" + id, "user.slice/libpod-" + id + ".scope", "user.slice/libpod-" + id + ".scope/container"} {
		if got, ok := podmanProcessCgroup("0::/"+group+"\n", id); !ok || group != got {
			t.Fatalf("failed to bind %q", group)
		}
	}
	for _, membership := range []string{
		"0::/\n",
		"0::/../libpod-" + id,
		"0::/libpod-" + id + "/unrelated",
		"0::/libpod-" + strings.Repeat("b", 64),
		"7:memory:/libpod-" + id,
	} {
		if _, ok := podmanProcessCgroup(membership, id); ok {
			t.Fatalf("accepted unbound cgroup: %q", membership)
		}
	}
}

func TestPodmanEffectiveLimitsRequireKernelValues(t *testing.T) {
	t.Parallel()
	limits := ContainerResourceLimits{CPUMillis: 555, MemoryMiB: 64}
	files := fstest.MapFS{
		"container/cpu.max":    {Data: []byte("55500 100000\n")},
		"container/memory.max": {Data: []byte("67108864\n")},
	}
	if _, err := checkPodmanCgroupLimits(files, "container", limits); err != nil {
		t.Fatal(err)
	}
	files["container/cpu.max"].Data = []byte("max 100000\n")
	if _, err := checkPodmanCgroupLimits(files, "container", limits); !errors.Is(err, ErrConflict) {
		t.Fatalf("unlimited CPU should conflict, got %v", err)
	}
	files["container/cpu.max"].Data = []byte("55500 100000\n")
	files["container/memory.max"].Data = []byte("max\n")
	if _, err := checkPodmanCgroupLimits(files, "container", limits); !errors.Is(err, ErrConflict) {
		t.Fatalf("unlimited memory should conflict, got %v", err)
	}
	delete(files, "container/memory.max")
	if _, err := checkPodmanCgroupLimits(files, "container", limits); !errors.Is(err, ErrConflict) {
		t.Fatalf("missing memory controller should conflict, got %v", err)
	}
}
