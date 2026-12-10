package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type CacheSnapshotProfile struct {
	Name         string `json:"name"`
	Engine       string `json:"engine"`
	EngineID     string `json:"engine_id"`
	EngineSocket string `json:"engine_socket"`
	DockerBinary string `json:"docker_binary"`
	ContainerID  string `json:"container_id"`
	Image        string `json:"image"`
	Username     string `json:"username,omitempty"`
	AuthFile     string `json:"auth_file,omitempty"`
	Repository   string `json:"repository"`
	BackupID     string `json:"backup_id"`
}

var errCacheProfile = errors.New("invalid cache snapshot profile")

func loadCacheSnapshot(path string) (CacheSnapshotProfile, error) {
	var p CacheSnapshotProfile
	if err := DecodeFile(path, &p); err != nil {
		return p, err
	}
	if !namePattern.MatchString(p.Name) || (p.Engine != "redis" && p.Engine != "valkey") ||
		!namePattern.MatchString(p.BackupID) || !imagePattern.MatchString(p.Image) || privateDirectory(p.Repository) != nil {
		return p, errCacheProfile
	}
	return p, nil
}

func (p CacheSnapshotProfile) validSource() bool {
	return identifier(p.EngineID) && safeAbsolute(p.EngineSocket) && safeAbsolute(p.DockerBinary) &&
		containerIDPattern.MatchString(p.ContainerID) &&
		(p.AuthFile == "" || safeAbsolute(p.AuthFile)) &&
		(p.Username == "" || (identifier(p.Username) && p.AuthFile != ""))
}

func (p CacheSnapshotProfile) docker(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, p.DockerBinary, append([]string{"--host", "unix://" + p.EngineSocket}, args...)...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	return cmd
}

func (p CacheSnapshotProfile) incarnation(ctx context.Context) (string, error) {
	engine, err := p.docker(ctx, "info", "--format", "{{.ID}}").Output()
	if err != nil || strings.TrimSpace(string(engine)) != p.EngineID {
		return "", errors.New("cache snapshot engine identity does not match")
	}
	doc, err := p.docker(ctx, "inspect", "--type=container", p.ContainerID).Output()
	var state []struct {
		ID     string
		Config struct{ Image string }
		State  struct {
			Running   bool
			StartedAt string
		}
	}
	if err != nil || len(doc) > 128<<10 || json.Unmarshal(doc, &state) != nil || len(state) != 1 ||
		state[0].ID != p.ContainerID || !state[0].State.Running || state[0].Config.Image != p.Image || state[0].State.StartedAt == "" {
		return "", errors.New("cache snapshot source container does not match")
	}
	return state[0].State.StartedAt, nil
}

func (p CacheSnapshotProfile) cli(ctx context.Context, args ...string) *exec.Cmd {
	command := []string{"exec", p.ContainerID}
	if p.AuthFile != "" {
		const loadAuth = `REDISCLI_AUTH="$(cat -- "$1")" || exit 1; export REDISCLI_AUTH; shift; exec "$@"`
		command = append(command, "/bin/sh", "-ec", loadAuth, "site-cache", p.AuthFile)
	}
	command = append(command, p.Engine+"-cli", "--raw", "-h", "127.0.0.1", "-p", "6379")
	if p.Username != "" {
		command = append(command, "--user", p.Username)
	}
	return p.docker(ctx, append(command, args...)...)
}

func (p CacheSnapshotProfile) inspectServer(ctx context.Context) error {
	info, err := p.cli(ctx, "INFO", "server", "replication").Output()
	if err != nil || len(info) > 64<<10 {
		return errors.New("unable to inspect cache snapshot source")
	}
	fields := make(map[string]string)
	for line := range strings.SplitSeq(string(info), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if ok {
			fields[key] = value
		}
	}
	switch p.Engine {
	case "redis":
		if fields["redis_version"] != "" && fields["valkey_version"] == "" &&
			fields["redis_mode"] == "standalone" && fields["role"] == "master" {
			return nil
		}
	case "valkey":
		if fields["valkey_version"] != "" && fields["server_mode"] == "standalone" && fields["role"] == "master" {
			return nil
		}
	}
	return errors.New("cache snapshot requires a standalone primary of the configured engine")
}

func BackupSiteCache(ctx context.Context, profile string) (SnapshotManifest, error) {
	p, err := loadCacheSnapshot(profile)
	if err != nil {
		return SnapshotManifest{}, err
	}
	return p.backup(ctx)
}

func (p CacheSnapshotProfile) backup(ctx context.Context) (SnapshotManifest, error) {
	if !p.validSource() {
		return SnapshotManifest{}, errCacheProfile
	}
	startedAt, err := p.incarnation(ctx)
	if err != nil {
		return SnapshotManifest{}, err
	}
	if err := p.inspectServer(ctx); err != nil {
		return SnapshotManifest{}, err
	}
	meta := SnapshotManifest{ID: p.BackupID, Engine: p.Engine, EngineID: p.EngineID, Source: p.Name, Image: p.Image}
	return writeSnapshot(ctx, p.Repository, meta, func(out io.Writer) error {
		if err := p.streamRDB(ctx, out); err != nil {
			return err
		}
		current, err := p.incarnation(ctx)
		if err != nil || current != startedAt {
			return errors.New("cache container changed during snapshot")
		}
		return nil
	})
}

func (p CacheSnapshotProfile) streamRDB(ctx context.Context, out io.Writer) error {
	rdbCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := p.cli(rdbCtx, "--rdb", "-")
	reader, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return errors.New("starting cache snapshot failed")
	}
	count, copyErr := copyCacheRDB(out, reader)
	if copyErr != nil {
		cancel()
	}
	if err := cmd.Wait(); err != nil || copyErr != nil || count < 16 {
		return errors.New("cache snapshot transfer did not complete")
	}
	return nil
}

func copyCacheRDB(dst io.Writer, src io.Reader) (int64, error) {
	var header [5]byte
	if _, err := io.ReadFull(src, header[:]); err != nil {
		return 0, err
	}
	if string(header[:]) != "REDIS" && string(header[:]) != "VALKE" {
		return 0, errors.New("invalid RDB header")
	}
	if _, err := dst.Write(header[:]); err != nil {
		return 0, err
	}
	n, err := io.Copy(dst, src)
	return int64(len(header)) + n, err
}

// StageCacheRestore 在新目录中生成可交给隔离实例的恢复制品。
func StageCacheRestore(ctx context.Context, profile, destination string) (SnapshotManifest, error) {
	p, err := loadCacheSnapshot(profile)
	if err != nil {
		return SnapshotManifest{}, err
	}
	parent := filepath.Dir(destination)
	if !safeAbsolute(destination) || privateDirectory(parent) != nil ||
		!namePattern.MatchString(filepath.Base(destination)) || !disjointSnapshotLocations(destination, p.Repository) {
		return SnapshotManifest{}, errors.New("restore requires a new protected cache directory")
	}
	meta, src, err := openSnapshot(p.Repository, p.BackupID)
	if err != nil {
		return SnapshotManifest{}, err
	}
	defer func() { _ = src.Close() }()
	if meta.Engine != p.Engine || meta.Source != p.Name || meta.Image != p.Image {
		return SnapshotManifest{}, errors.New("cache snapshot does not match recovery profile")
	}
	stage, err := os.MkdirTemp(parent, ".cache-restore-")
	if err != nil {
		return SnapshotManifest{}, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	file, err := os.OpenFile(filepath.Join(stage, "dump.rdb"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return SnapshotManifest{}, err
	}
	hash := sha256.New()
	checked := &snapshotWriter{ctx: ctx, dst: io.MultiWriter(file, hash)}
	n, err := copyCacheRDB(checked, io.LimitReader(src, meta.Bytes+1))
	if closeErr := errors.Join(file.Sync(), file.Close()); closeErr != nil {
		return SnapshotManifest{}, closeErr
	}
	if err != nil || n != meta.Bytes || hex.EncodeToString(hash.Sum(nil)) != meta.SHA256 {
		return SnapshotManifest{}, errors.New("cache snapshot checksum mismatch")
	}
	if err := publishSnapshotDirectory(stage, destination); err != nil {
		return SnapshotManifest{}, err
	}
	return meta, nil
}
