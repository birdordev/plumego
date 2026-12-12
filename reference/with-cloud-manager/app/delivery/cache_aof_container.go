package delivery

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const cacheAOFLabel = "dev.plumego.cache-aof.binding"
const cacheAOFNetworkLabel = "dev.plumego.cache-aof.destination"

type cacheAOFNode struct {
	id      string
	started string
	status  string
	ip      netip.Addr
}

func (p CacheAOFApprovalProfile) docker(ctx context.Context, args ...string) *exec.Cmd {
	return (snapshotContainer{EngineSocket: p.EngineSocket, DockerBinary: p.DockerBinary}).docker(ctx, args...)
}

func (p CacheAOFApprovalProfile) nodeName(index int) string {
	return fmt.Sprintf("%s-aof-%02d", p.Name, index+1)
}

func (p CacheAOFApprovalProfile) args() []string {
	args := []string{p.Engine + "-server", "--dir", "/data", "--port", "6379", "--databases", "1", "--save", "", "--appendonly", "yes",
		"--aof-load-truncated", "no", "--auto-aof-rewrite-percentage", "0", "--enable-protected-configs", "no"}
	if p.NetworkID == "" {
		return append(args, "--bind", "127.0.0.1", "--protected-mode", "yes")
	}
	return append(args, "--bind", "0.0.0.0", "--protected-mode", "no", "--cluster-enabled", "yes", "--cluster-config-file", "nodes.conf")
}

func (p CacheAOFApprovalProfile) networkMode() string {
	if p.NetworkID == "" {
		return "none"
	}
	return p.NetworkID
}

func (p CacheAOFApprovalProfile) verifyEngine(ctx context.Context) error {
	engine, err := p.docker(ctx, "info", "--format", "{{.ID}}").Output()
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(engine)) != p.EngineID {
		return errors.New("cache AOF Docker engine changed")
	}
	return p.docker(ctx, "image", "inspect", "--format", "{{.Id}}", p.Image).Run()
}

func (p CacheAOFApprovalProfile) verifyNetwork(ctx context.Context, nodes []cacheAOFNode) error {
	if p.NetworkID == "" {
		return nil
	}
	doc, err := p.docker(ctx, "network", "inspect", p.NetworkID).Output()
	if err != nil {
		return err
	}
	var networks []struct {
		ID, Driver, Scope string
		Internal          bool
		EnableIPv6        bool
		Options           map[string]string
		Labels            map[string]string
		Containers        map[string]struct{ Name string }
	}
	if err := decodeCacheDockerJSON(doc, &networks); err != nil {
		return err
	}
	if len(networks) != 1 {
		return errCacheAOFRestore
	}
	n := networks[0]
	if n.ID != p.NetworkID || n.Driver != "bridge" || n.Scope != "local" || !n.Internal || n.EnableIPv6 || n.Labels[cacheAOFNetworkLabel] != p.Name ||
		n.Options["com.docker.network.bridge.gateway_mode_ipv4"] != "isolated" {
		return errors.New("cache AOF requires an isolated internal Docker bridge")
	}
	allowed := make(map[string]string, len(nodes))
	for i, node := range nodes {
		if node.id != "" {
			allowed[node.id] = p.nodeName(i)
		}
	}
	for id, member := range n.Containers {
		if allowed[id] != member.Name || member.Name == "" {
			return errors.New("cache AOF network contains another workload")
		}
	}
	return nil
}

func decodeCacheDockerJSON(data []byte, dst any) error {
	if len(data) > 256<<10 {
		return errCacheAOFRestore
	}
	return json.Unmarshal(data, dst)
}

func (p CacheAOFApprovalProfile) inspectNode(ctx context.Context, index int, binding string) (cacheAOFNode, error) {
	name := p.nodeName(index)
	result, err := p.docker(ctx, "container", "ls", "--all", "--quiet", "--no-trunc", "--filter", "name=^/"+name+"$").Output()
	if err != nil {
		return cacheAOFNode{}, err
	}
	id := strings.TrimSpace(string(result))
	if id == "" {
		return cacheAOFNode{}, nil
	}
	if !containerIDPattern.MatchString(id) {
		return cacheAOFNode{}, errCacheAOFRestore
	}
	doc, err := p.docker(ctx, "container", "inspect", id).Output()
	if err != nil {
		return cacheAOFNode{}, err
	}
	return p.decodeNode(doc, id, name, binding)
}

func (p CacheAOFApprovalProfile) decodeNode(doc []byte, id, name, binding string) (cacheAOFNode, error) {
	var containers []struct {
		ID, Name string
		Config   struct {
			Image  string
			Cmd    []string
			Labels map[string]string
		}
		State      struct{ Status, StartedAt string }
		HostConfig struct {
			NetworkMode     string
			ReadonlyRootfs  bool
			Privileged      bool
			PublishAllPorts bool
			PortBindings    map[string]json.RawMessage
			RestartPolicy   struct{ Name string }
		}
		Mounts []struct {
			Type, Destination string
			RW                bool
		}
		NetworkSettings struct {
			Networks map[string]struct{ NetworkID, IPAddress string }
		}
	}
	if err := decodeCacheDockerJSON(doc, &containers); err != nil {
		return cacheAOFNode{}, err
	}
	if len(containers) != 1 {
		return cacheAOFNode{}, errCacheAOFRestore
	}
	c := containers[0]
	h := c.HostConfig
	if c.ID != id || c.Name != "/"+name || c.Config.Image != p.Image || c.Config.Labels[cacheAOFLabel] != binding ||
		!slices.Equal(c.Config.Cmd, p.args()) || h.NetworkMode != p.networkMode() || h.Privileged || !h.ReadonlyRootfs ||
		h.PublishAllPorts || len(h.PortBindings) != 0 || h.RestartPolicy.Name != "no" || len(c.Mounts) != 1 ||
		c.Mounts[0].Type != "volume" || c.Mounts[0].Destination != "/data" || !c.Mounts[0].RW {
		return cacheAOFNode{}, errors.New("cache AOF target container conflicts with approval")
	}
	node := cacheAOFNode{id: c.ID, status: c.State.Status, started: c.State.StartedAt}
	if node.status == "created" {
		return node, nil
	}
	if node.status != "running" {
		return node, errors.New("cache AOF target exited or requires site reconciliation")
	}
	if p.NetworkID != "" {
		if len(c.NetworkSettings.Networks) != 1 {
			return node, errCacheAOFRestore
		}
		for _, endpoint := range c.NetworkSettings.Networks {
			ip, err := netip.ParseAddr(endpoint.IPAddress)
			if err != nil {
				return node, err
			}
			if endpoint.NetworkID != p.NetworkID || !ip.Is4() || !ip.IsPrivate() {
				return node, errCacheAOFRestore
			}
			node.ip = ip
		}
	}
	return node, nil
}

func (p CacheAOFApprovalProfile) createNode(ctx context.Context, index int, binding string) error {
	args := []string{"container", "create", "--pull=never", "--name", p.nodeName(index), "--label", cacheAOFLabel + "=" + binding,
		"--network", p.networkMode(), "--read-only", "--restart=no", "--no-healthcheck", "--volume", "/data", p.Image}
	return p.docker(ctx, append(args, p.args()...)...).Run()
}

func (p CacheAOFApprovalProfile) uploadNode(ctx context.Context, node cacheAOFNode, shard CacheAOFShard, staged string) error {
	cmd := p.docker(ctx, "container", "cp", "-", node.id+":/data")
	pipe, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return errors.Join(err, pipe.Close())
	}
	return errors.Join(writeCacheAOFArchive(ctx, pipe, filepath.Join(staged, shard.Name, "appendonlydir"), shard), pipe.Close(), cmd.Wait())
}

func writeCacheAOFArchive(ctx context.Context, dst io.Writer, directory string, shard CacheAOFShard) (retErr error) {
	archive := tar.NewWriter(dst)
	defer func() { retErr = errors.Join(retErr, archive.Close()) }()
	if err := archive.WriteHeader(&tar.Header{Name: "appendonlydir", Typeflag: tar.TypeDir, Mode: 0700}); err != nil {
		return err
	}
	names := make([]string, 0, len(shard.Files)+1)
	names = append(names, cacheAOFManifest)
	for name := range shard.Files {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if err := writeCacheAOFArchiveFile(ctx, archive, directory, name); err != nil {
			return err
		}
	}
	return nil
}

func writeCacheAOFArchiveFile(ctx context.Context, archive *tar.Writer, directory, name string) (retErr error) {
	file, err := os.Open(filepath.Join(directory, name))
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if err := archive.WriteHeader(&tar.Header{Name: "appendonlydir/" + name, Typeflag: tar.TypeReg, Mode: 0600, Size: info.Size()}); err != nil {
		return err
	}
	written, err := io.Copy(archive, workspaceCopyReader{ctx: ctx, source: file})
	if err != nil {
		return err
	}
	if written != info.Size() {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func (p CacheAOFApprovalProfile) command(ctx context.Context, node cacheAOFNode, address string, redirect bool, args ...string) (string, error) {
	cli := []string{"exec", node.id, p.Engine + "-cli", "-e", "--raw", "-h", address, "-p", "6379"}
	if redirect {
		cli = append(cli, "-c")
	}
	cmd := p.docker(ctx, append(cli, args...)...)
	var out bytes.Buffer
	cmd.Stdout = &snapshotWriter{ctx: ctx, dst: &out, limit: 256 << 10}
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.String()), nil
}

func (p CacheAOFApprovalProfile) ready(ctx context.Context, node cacheAOFNode) error {
	ready, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	timer := time.NewTicker(time.Second)
	defer timer.Stop()
	for {
		pong, err := p.command(ready, node, "127.0.0.1", false, "PING")
		if err == nil && pong == "PONG" {
			return nil
		}
		select {
		case <-ready.Done():
			return errors.Join(errors.New("cache AOF target did not become ready"), ready.Err(), err)
		case <-timer.C:
		}
	}
}
