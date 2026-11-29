package kvmapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/internal/kvm"
)

type kvmLiveMigrationTarget struct {
	host, vm, migration string
	generation          int64
}

type KVMLiveMigrationRunner struct {
	KVMProbe
	Write    VirshReader
	Remote   func(context.Context, *url.URL, ...string) ([]byte, error)
	BootFile func(string, int64) error
}

type kvmLiveMigrationProfile struct {
	Destinations map[string]string `json:"destinations,omitempty"`
	Sources      map[string]string `json:"sources,omitempty"`
}

type kvmLiveMigrationPeers struct {
	destinations map[string]*url.URL
	sources      map[string]*url.URL
}

var kvmMigrationDNSLabel = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

func ParseKVMLiveMigrationTarget(args []string) (kvmLiveMigrationTarget, bool) {
	if len(args) != 8 || !kvmUnitName.MatchString(args[4]) || !kvmMachineUUID.MatchString(args[6]) || !kvmUnitName.MatchString(args[7]) {
		return kvmLiveMigrationTarget{}, false
	}
	generation, err := strconv.ParseInt(args[5], 10, 64)
	if err != nil || generation < 1 {
		return kvmLiveMigrationTarget{}, false
	}
	return kvmLiveMigrationTarget{host: args[4], vm: args[6], migration: args[7], generation: generation}, true
}

func readKVMLiveProfile(input io.Reader) (kvmLiveMigrationPeers, error) {
	data, err := projecthttp.ReadInput(input, 16<<10)
	if err != nil {
		return kvmLiveMigrationPeers{}, err
	}
	var profile kvmLiveMigrationProfile
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&profile) != nil || decoder.Decode(new(any)) != io.EOF {
		return kvmLiveMigrationPeers{}, errors.New("invalid local KVM migration profile")
	}
	destinations, err := parseKVMLivePeers(profile.Destinations)
	if err != nil {
		return kvmLiveMigrationPeers{}, err
	}
	sources, err := parseKVMLivePeers(profile.Sources)
	return kvmLiveMigrationPeers{destinations: destinations, sources: sources}, err
}

func parseKVMLivePeers(peers map[string]string) (map[string]*url.URL, error) {
	invalid := errors.New("invalid local KVM migration peer")
	if len(peers) > 64 {
		return nil, invalid
	}
	result := make(map[string]*url.URL, len(peers))
	for id, raw := range peers {
		target, err := parseKVMLiveDestination(raw)
		if err != nil || !kvmUnitName.MatchString(id) {
			return nil, invalid
		}
		result[id] = target
	}
	return result, nil
}

func parseKVMLiveDestination(raw string) (*url.URL, error) {
	target, err := url.Parse(raw)
	if err != nil || target.Scheme != "qemu+tls" || target.Hostname() == "" || target.User != nil ||
		target.EscapedPath() != "/system" || target.RawQuery != "" || target.ForceQuery || strings.Contains(raw, "#") ||
		len(target.Hostname()) > 253 || (target.Host != target.Hostname() && target.Port() == "") {
		return nil, ErrKVMUnsafeTarget
	}
	for _, label := range strings.Split(target.Hostname(), ".") {
		if !kvmMigrationDNSLabel.MatchString(label) {
			return nil, ErrKVMUnsafeTarget
		}
	}
	if port := target.Port(); port != "" {
		if value, err := strconv.ParseUint(port, 10, 16); err != nil || value == 0 {
			return nil, ErrKVMUnsafeTarget
		}
	}
	return target, nil
}

type kvmLiveMigrationAgent struct {
	api    KVMVMAPI
	target *url.URL
	host   kvm.Host
	runner KVMLiveMigrationRunner
	peers  kvmLiveMigrationPeers
}

func RunKVMLiveMigration(ctx context.Context, api KVMVMAPI, target kvmLiveMigrationTarget, input io.Reader, output io.Writer, runner KVMLiveMigrationRunner) error {
	peers, err := readKVMLiveProfile(input)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	var host kvm.Host
	if err := api.request(ctx, api.Target, http.MethodGet, nil, &host); err != nil {
		return err
	}
	if host.ID != target.host || host.Generation != target.generation || !kvmMachineUUID.MatchString(host.UUID) || host.FenceState != "" {
		return ErrKVMUnsafeTarget
	}
	caps, err := runner.Read(ctx, "capabilities")
	if err != nil {
		return err
	}
	if _, err := readKVMMemory(caps, host.UUID); err != nil {
		return err
	}
	agent := kvmLiveMigrationAgent{api: api, target: api.Target.JoinPath("live-migrations", target.vm, target.migration),
		host: host, runner: runner, peers: peers}
	work, err := agent.command(ctx, kvm.LiveMigrationCommand{Action: "inspect"})
	if err != nil {
		return err
	}
	m := work.Migration
	if m.ID != target.migration || m.VM != target.vm || work.VM.ID != target.vm || (m.Source != host.ID && m.Target != host.ID) {
		return ErrKVMUnsafeTarget
	}
	if (m.Source == host.ID && work.SourceUUID != host.UUID) || (m.Target == host.ID && work.TargetUUID != host.UUID) {
		return ErrKVMUnsafeTarget
	}
	if m.Status == "pending" || m.Status == "completed" || m.Status == "rejected" || m.Status == "aborted" {
		return json.NewEncoder(output).Encode(m)
	}
	agent.runner.shared, err = loadKVMSharedStorage(ctx, api, host)
	if err != nil {
		return err
	}
	if m.Source == host.ID {
		work, err = agent.sourceStep(ctx, work)
	} else {
		work, err = agent.targetStep(ctx, work)
	}
	if work.Migration.ID == "" {
		return err
	}
	return errors.Join(err, json.NewEncoder(output).Encode(work.Migration))
}

func (agent kvmLiveMigrationAgent) command(ctx context.Context, command kvm.LiveMigrationCommand) (kvm.LiveMigrationWork, error) {
	command.AgentIdentity = kvm.AgentIdentity{UUID: agent.host.UUID, Generation: agent.host.Generation}
	var work kvm.LiveMigrationWork
	err := agent.api.request(ctx, agent.target, http.MethodPost, command, &work)
	return work, err
}

func (agent kvmLiveMigrationAgent) targetStep(ctx context.Context, work kvm.LiveMigrationWork) (kvm.LiveMigrationWork, error) {
	m := work.Migration
	if m.Status == "dispatched" {
		return work, nil
	}
	vm := work.VM
	vm.Host, vm.Generation = agent.host.ID, agent.host.Generation
	if m.TargetGeneration != agent.host.Generation || !validKVMVMSpec(vm, agent.host) || vm.Address != "" {
		return kvm.LiveMigrationWork{}, ErrKVMUnsafeTarget
	}
	network, err := liveKVMNetwork(ctx, agent.runner.Read, vm.Network)
	if err != nil {
		return kvm.LiveMigrationWork{}, err
	}
	if err := liveKVMVolume(ctx, agent.runner, vm); err != nil {
		return kvm.LiveMigrationWork{}, err
	}
	cmd := kvm.LiveMigrationCommand{Revision: m.Revision, NetworkSHA256: network.digest, SourceUUID: work.SourceUUID}
	switch m.Status {
	case "approved":
		absent, err := liveKVMAbsent(ctx, agent.runner.Read, vm.ID)
		if err != nil || !absent {
			return kvm.LiveMigrationWork{}, errors.Join(ErrKVMUnsafeTarget, err)
		}
		cmd.Action = "prepare"
	case "source_departed":
		cmd.MAC, err = liveKVMDomainMAC(ctx, agent.runner.Read, vm, network)
		if err != nil || cmd.MAC != m.MAC || network.digest != m.NetworkSHA256 {
			return kvm.LiveMigrationWork{}, errors.Join(ErrKVMUnsafeTarget, err)
		}
		cmd.Action = "complete"
	default:
		return kvm.LiveMigrationWork{}, ErrKVMUnsafeTarget
	}
	if err := agent.verifySourcePeer(ctx, work, cmd.Action == "complete"); err != nil {
		return kvm.LiveMigrationWork{}, err
	}
	return agent.command(ctx, cmd)
}

func (agent kvmLiveMigrationAgent) sourceStep(ctx context.Context, work kvm.LiveMigrationWork) (kvm.LiveMigrationWork, error) {
	m, vm := work.Migration, work.VM
	if m.SourceGeneration != agent.host.Generation || !validKVMVMSpec(vm, agent.host) || vm.Address != "" {
		return kvm.LiveMigrationWork{}, ErrKVMUnsafeTarget
	}
	switch m.Status {
	case "source_departed":
		return work, nil
	case "dispatched":
		return agent.observeDeparture(ctx, work)
	case "approved":
		if m.PreparedAt == nil {
			return work, nil
		}
	default:
		return kvm.LiveMigrationWork{}, ErrKVMUnsafeTarget
	}
	if m.PreparedSourceUUID != work.SourceUUID {
		return kvm.LiveMigrationWork{}, errors.New("KVM migration requires fresh target preparation with source verification")
	}
	destination := agent.peers.destinations[m.Target]
	if destination == nil {
		return kvm.LiveMigrationWork{}, errors.New("KVM target is missing from the local migration profile")
	}
	mac, err := agent.checkSourceDispatch(ctx, work, destination)
	if err != nil {
		return kvm.LiveMigrationWork{}, err
	}
	armed, err := agent.command(ctx, kvm.LiveMigrationCommand{Action: "arm", Revision: m.Revision,
		NetworkSHA256: m.NetworkSHA256, MAC: mac, VerifyBeforeWrite: true})
	if err != nil {
		return kvm.LiveMigrationWork{}, err
	}
	if armed.Migration.ID != m.ID || armed.Migration.Status != "dispatched" || armed.Migration.Revision != m.Revision+1 ||
		armed.Migration.MAC != mac || armed.VM != vm || armed.SourceUUID != work.SourceUUID || armed.TargetUUID != work.TargetUUID {
		return kvm.LiveMigrationWork{}, ErrKVMUnsafeTarget
	}
	if latest, err := agent.checkSourceDispatch(ctx, armed, destination); err != nil || latest != mac {
		return armed, errors.Join(ErrKVMUnsafeTarget, err)
	}
	current, err := agent.command(ctx, kvm.LiveMigrationCommand{Action: "verify", Revision: armed.Migration.Revision,
		NetworkSHA256: m.NetworkSHA256, MAC: mac})
	if err != nil || current.Migration.ID != m.ID || current.Migration.Revision != armed.Migration.Revision ||
		current.Migration.Status != "dispatched" || current.VM != vm {
		return armed, errors.Join(ErrKVMUnsafeTarget, err)
	}
	_, writeErr := agent.runner.Write(ctx, "migrate", "--live", "--p2p", "--tunnelled", "--persistent",
		"--undefinesource", "--change-protection", "--abort-on-error", vm.ID, destination.String())
	observed, observeErr := agent.observeDeparture(ctx, armed)
	return observed, errors.Join(writeErr, observeErr)
}

func (agent kvmLiveMigrationAgent) checkSourceDispatch(ctx context.Context, work kvm.LiveMigrationWork, destination *url.URL) (string, error) {
	if err := liveKVMVolume(ctx, agent.runner, work.VM); err != nil {
		return "", err
	}
	local, err := liveKVMNetwork(ctx, agent.runner.Read, work.VM.Network)
	if err != nil || local.digest != work.Migration.NetworkSHA256 {
		return "", errors.Join(errKVMNetworkMapping, err)
	}
	remote, err := agent.authenticatedPeer(ctx, destination, work.TargetUUID)
	if err != nil {
		return "", err
	}
	targetNetwork, err := liveKVMNetwork(ctx, remote, work.VM.Network)
	if err != nil || targetNetwork != local {
		return "", errors.Join(errKVMNetworkMapping, err)
	}
	if _, err := inspectLiveKVMStorage(ctx, remote, agent.runner.shared, work.VM); err != nil {
		return "", err
	}
	absent, err := liveKVMAbsent(ctx, remote, work.VM.ID)
	if err != nil || !absent {
		return "", errors.Join(ErrKVMUnsafeTarget, err)
	}
	return liveKVMDomainMAC(ctx, agent.runner.Read, work.VM, local)
}

func (agent kvmLiveMigrationAgent) verifySourcePeer(ctx context.Context, work kvm.LiveMigrationWork, requireAbsence bool) error {
	endpoint := agent.peers.sources[work.Migration.Source]
	if endpoint == nil {
		return errors.New("KVM source is missing from the local migration profile")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	source, err := agent.authenticatedPeer(ctx, endpoint, work.SourceUUID)
	if err != nil {
		return err
	}
	if requireAbsence {
		absent, err := liveKVMAbsent(ctx, source, work.VM.ID)
		if err != nil || !absent {
			return errors.Join(ErrKVMUnsafeTarget, err)
		}
	}
	return nil
}

func (agent kvmLiveMigrationAgent) authenticatedPeer(ctx context.Context, uri *url.URL, uuid string) (VirshReader, error) {
	if uri == nil || agent.runner.Remote == nil || !kvmMachineUUID.MatchString(uuid) {
		return nil, ErrKVMUnsafeTarget
	}
	read := func(ctx context.Context, args ...string) ([]byte, error) {
		return agent.runner.Remote(ctx, uri, args...)
	}
	caps, err := read(ctx, "capabilities")
	if err != nil {
		return nil, errors.Join(ErrKVMUnsafeTarget, err)
	}
	if _, err := readKVMMemory(caps, uuid); err != nil {
		return nil, err
	}
	return read, nil
}

func (agent kvmLiveMigrationAgent) observeDeparture(ctx context.Context, work kvm.LiveMigrationWork) (kvm.LiveMigrationWork, error) {
	absent, err := liveKVMAbsent(ctx, agent.runner.Read, work.VM.ID)
	if err != nil || !absent {
		return work, err
	}
	return agent.command(ctx, kvm.LiveMigrationCommand{Action: "depart", Revision: work.Migration.Revision})
}
