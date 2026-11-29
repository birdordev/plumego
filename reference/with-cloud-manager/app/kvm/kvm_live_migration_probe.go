package kvmapp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"net"
	"path/filepath"
	"slices"
	"strings"

	"with-cloud-manager/internal/kvm"
)

type liveKVMBridge struct {
	digest, isolation string
}

func liveKVMNetwork(ctx context.Context, read VirshReader, name string) (liveKVMBridge, error) {
	networks, err := read(ctx, "net-list", "--name")
	if err != nil {
		return liveKVMBridge{}, err
	}
	if !slices.Contains(strings.Fields(string(networks)), name) {
		return liveKVMBridge{}, errKVMNetworkMapping
	}
	var bridge liveKVMBridge
	for _, flags := range [][]string{nil, {"--inactive"}} {
		raw, err := read(ctx, append([]string{"net-dumpxml", "--network", name}, flags...)...)
		if err != nil {
			return liveKVMBridge{}, err
		}
		observed, err := readLiveKVMBridge(raw, name)
		if err != nil || (bridge.digest != "" && observed != bridge) {
			return liveKVMBridge{}, errKVMNetworkMapping
		}
		bridge = observed
	}
	return bridge, nil
}

func readLiveKVMBridge(raw []byte, name string) (liveKVMBridge, error) {
	var network struct {
		XMLName xml.Name `xml:"network"`
		Name    string   `xml:"name"`
		UUID    string   `xml:"uuid"`
		Forward []struct {
			Mode       string     `xml:"mode,attr"`
			Device     string     `xml:"dev,attr"`
			Interfaces []struct{} `xml:"interface"`
		} `xml:"forward"`
		Bridges []struct {
			Name string `xml:"name,attr"`
		} `xml:"bridge"`
		Ports        []kvmPort  `xml:"port"`
		Addresses    []struct{} `xml:"ip"`
		VLANs        []struct{} `xml:"vlan"`
		PortGroups   []struct{} `xml:"portgroup"`
		VirtualPorts []struct{} `xml:"virtualport"`
	}
	if xml.Unmarshal(raw, &network) != nil || network.Name != name || !kvmMachineUUID.MatchString(network.UUID) ||
		len(network.Forward) != 1 || network.Forward[0].Mode != "bridge" || network.Forward[0].Device != "" ||
		len(network.Forward[0].Interfaces) != 0 || len(network.Bridges) != 1 ||
		!kvmUnitName.MatchString(network.Bridges[0].Name) || len(network.Addresses) != 0 || len(network.VLANs) != 0 ||
		len(network.PortGroups) != 0 || len(network.VirtualPorts) != 0 || len(network.Ports) > 1 {
		return liveKVMBridge{}, errKVMNetworkMapping
	}
	config := name + "/" + network.UUID + "/" + network.Bridges[0].Name
	isolation := "no"
	if len(network.Ports) == 1 {
		isolation = network.Ports[0].Isolated
		switch isolation {
		case "yes":
			config += "/port-isolated"
		case "no":
		default:
			return liveKVMBridge{}, errKVMNetworkMapping
		}
	}
	hash := sha256.Sum256([]byte(config))
	return liveKVMBridge{digest: hex.EncodeToString(hash[:]), isolation: isolation}, nil
}

func liveKVMVolume(ctx context.Context, runner KVMLiveMigrationRunner, vm kvm.VM) error {
	pool, err := inspectLiveKVMStorage(ctx, runner.Read, runner.shared, vm)
	if err != nil {
		return err
	}
	path, err := runner.sharedPoolPath(ctx, pool)
	if err != nil {
		return err
	}
	if _, err := runner.poolFreeMiB(path); err != nil {
		return err
	}
	if err := runner.BootFile(filepath.Join(path, vm.Volume), vm.ImageSizeBytes); err != nil {
		return err
	}
	return nil
}

func inspectLiveKVMStorage(ctx context.Context, read VirshReader, spec kvm.SharedStorageSpec, vm kvm.VM) (KVMPoolXML, error) {
	if spec.ID == "" || spec.ID != vm.SharedStoragePool {
		return KVMPoolXML{}, ErrKVMUnsafeTarget
	}
	pools, err := read(ctx, "pool-list", "--name", "--persistent")
	if err != nil {
		return KVMPoolXML{}, err
	}
	if !slices.Contains(strings.Fields(string(pools)), vm.StoragePool) {
		return KVMPoolXML{}, ErrKVMUnsafeTarget
	}
	active, err := readKVMPoolXML(ctx, read, vm.StoragePool, false)
	if err != nil {
		return KVMPoolXML{}, err
	}
	persistent, err := readKVMPoolXML(ctx, read, vm.StoragePool, true)
	if err != nil {
		return KVMPoolXML{}, err
	}
	if active.Path == "/" || active.Path != persistent.Path || !active.matchesNFS(spec.SharedStorageSource) ||
		!persistent.matchesNFS(spec.SharedStorageSource) {
		return KVMPoolXML{}, ErrKVMUnsafeTarget
	}
	if _, err := readKVMRawVolume(ctx, read, vm, active.Path); err != nil {
		return KVMPoolXML{}, err
	}
	return active, verifyKVMVolumeExclusive(ctx, read, vm, filepath.Join(active.Path, vm.Volume))
}

func liveKVMDomainMAC(ctx context.Context, read VirshReader, vm kvm.VM, bridge liveKVMBridge) (string, error) {
	persistent, err := localKVMUUIDs(ctx, read, "--persistent")
	if err != nil {
		return "", err
	}
	if !slices.Contains(persistent, vm.ID) {
		return "", ErrKVMUnsafeTarget
	}
	state, err := read(ctx, "domstate", vm.ID)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(string(state)) != "running" {
		return "", ErrKVMUnsafeTarget
	}
	var expected string
	for _, inactive := range []bool{true, false} {
		domain, err := readDomain(ctx, read, vm.ID, inactive)
		if err != nil {
			return "", err
		}
		if !domain.matches(vm) || domain.OS.NVRAM != nil || domain.OS.Varstore != nil || len(domain.TPMDevices) != 0 ||
			domain.Disks[0].Driver.Cache != "none" || domain.Networks[0].MAC == nil {
			return "", ErrKVMUnsafeTarget
		}
		if ports := domain.Networks[0].Ports; len(ports) > 1 || len(ports) == 1 && ports[0].Isolated != bridge.isolation {
			return "", errKVMNetworkMapping
		}
		address, err := net.ParseMAC(domain.Networks[0].MAC.Address)
		if err != nil || len(address) != 6 || address[0]&1 != 0 || (expected != "" && address.String() != expected) {
			return "", ErrKVMUnsafeTarget
		}
		expected = address.String()
	}
	return expected, nil
}

func liveKVMAbsent(ctx context.Context, read VirshReader, id string) (bool, error) {
	ids, err := localKVMUUIDs(ctx, read)
	return !slices.Contains(ids, id), err
}
