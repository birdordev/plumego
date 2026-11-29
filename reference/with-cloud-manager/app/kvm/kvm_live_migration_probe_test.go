package kvmapp

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

const testBridgeNetwork = `<network><name>app</name><uuid>feaa8a19-4765-4bb4-a383-3a1011ba0088</uuid><forward mode="bridge"/><bridge name="br-prod"/></network>`

func TestKVMLiveBridgePortPolicy(t *testing.T) {
	const baseline = "08e9f3f19a62090f21ae2b80b5ffc6c59b40846672747bf0a128b4e3bd0b79fa"
	for _, fragment := range []string{"", `<port isolated="no"/>`} {
		raw := strings.Replace(testBridgeNetwork, "</network>", fragment+"</network>", 1)
		if bridge, err := readLiveKVMBridge([]byte(raw), "app"); err != nil || bridge.digest != baseline || bridge.isolation != "no" {
			t.Fatalf("default bridge digest changed for %q: %+v %v", fragment, bridge, err)
		}
	}
	isolated := strings.Replace(testBridgeNetwork, "</network>", `<port isolated="yes"/></network>`, 1)
	if bridge, err := readLiveKVMBridge([]byte(isolated), "app"); err != nil || bridge.digest == baseline || bridge.isolation != "yes" {
		t.Fatalf("isolated bridge did not get a distinct digest: %+v %v", bridge, err)
	}
	for _, fragment := range []string{
		`<port isolated="true"/>`, `<port isolated="yes"/><port isolated="no"/>`,
		`<virtualport type="openvswitch"/>`, `<vlan><tag id="8"/></vlan>`, `<portgroup name="other"/>`,
	} {
		raw := strings.Replace(testBridgeNetwork, "</network>", fragment+"</network>", 1)
		if _, err := readLiveKVMBridge([]byte(raw), "app"); !errors.Is(err, errKVMNetworkMapping) {
			t.Errorf("accepted unsupported bridge configuration %q: %v", fragment, err)
		}
	}
	for _, forward := range []string{`<forward mode="bridge" dev="eno1"/>`, `<forward mode="bridge"><interface dev="eno1"/></forward>`} {
		raw := strings.Replace(testBridgeNetwork, `<forward mode="bridge"/>`, forward, 1)
		if _, err := readLiveKVMBridge([]byte(raw), "app"); !errors.Is(err, errKVMNetworkMapping) {
			t.Errorf("accepted a physical device instead of the named bridge: %v", err)
		}
	}
}

func TestKVMLiveBridgeChecksActiveAndPersistentIsolation(t *testing.T) {
	active := strings.Replace(testBridgeNetwork, "</network>", `<port isolated="yes"/></network>`, 1)
	persistent := testBridgeNetwork
	read := func(_ context.Context, args ...string) ([]byte, error) {
		switch {
		case slices.Equal(args, []string{"net-list", "--name"}):
			return []byte("app"), nil
		case slices.Equal(args, []string{"net-dumpxml", "--network", "app"}):
			return []byte(active), nil
		case slices.Equal(args, []string{"net-dumpxml", "--network", "app", "--inactive"}):
			return []byte(persistent), nil
		default:
			t.Fatalf("unexpected libvirt query: %v", args)
			return nil, nil
		}
	}
	if _, err := liveKVMNetwork(t.Context(), read, "app"); !errors.Is(err, errKVMNetworkMapping) {
		t.Fatalf("accepted isolation drift between active and persistent bridges: %v", err)
	}
	persistent = active
	if _, err := liveKVMNetwork(t.Context(), read, "app"); err != nil {
		t.Fatalf("rejected matching isolated bridges: %v", err)
	}
}

func TestKVMLiveMigrationTLSAllowlist(t *testing.T) {
	if dest, err := parseKVMLiveDestination("qemu+tls://node-02.example.test:16514/system"); err != nil || dest.Hostname() != "node-02.example.test" {
		t.Fatalf("rejected a valid TLS endpoint: %v", err)
	}
	for _, raw := range []string{
		"qemu+tcp://host/system",
		"qemu+ssh://host/system",
		"qemu+tls://user@host/system",
		"qemu+tls://host/system?no_verify=1",
		"qemu+tls://host/system#",
		"qemu+tls://host/session",
		"qemu+tls://host:0/system",
		"qemu+tls://host:65536/system",
		"qemu+tls://host:/system",
	} {
		if dest, err := parseKVMLiveDestination(raw); err == nil {
			t.Fatalf("accepted disallowed endpoint: %s", dest)
		}
	}
}
