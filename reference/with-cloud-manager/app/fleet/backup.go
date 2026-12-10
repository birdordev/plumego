package fleet

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

//go:embed scripts/backup.sh
var backupScript string

const maxSnapshot = 4 << 30

type StreamingRemote interface {
	Remote
	Stream(context.Context, Node, string, []string, io.Reader, io.Writer) error
}

type Backup struct {
	Site       string    `json:"site"`
	Fleet      string    `json:"fleet"`
	ClusterUID string    `json:"cluster_uid"`
	Server     string    `json:"server"`
	ServerID   string    `json:"server_system_id"`
	Version    string    `json:"version"`
	SHA256     string    `json:"sha256"`
	Bytes      int64     `json:"bytes"`
	CapturedAt time.Time `json:"captured_at"`
}

func (s Station) Backup(ctx context.Context, server Node, dir string) (Backup, error) {
	stream, ok := s.Remote.(StreamingRemote)
	if !ok || server.Role != "server" || !filepath.IsAbs(dir) {
		return Backup{}, errors.New("backup requires a server, streaming SSH and an absolute destination")
	}
	cluster, err := s.clusterNodes(ctx, server, true)
	if err != nil || !cluster[server.Name].matches(server) || !cluster[server.Name].Ready() || !s.localEtcdReady(ctx, server) {
		return Backup{}, errors.New("snapshot source is not a healthy fleet server")
	}
	uid, err := s.kubeUIDAt(ctx, server, "namespace", "", "kube-system")
	if err != nil {
		return Backup{}, err
	}
	parent := filepath.Dir(dir)
	if err := privateDirectory(parent); err != nil {
		return Backup{}, err
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return Backup{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(filepath.Join(dir, "snapshot"))
			_ = os.Remove(filepath.Join(dir, "manifest.json"))
			_ = os.Remove(dir)
		}
	}()
	snapshot, err := os.OpenFile(filepath.Join(dir, "snapshot"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return Backup{}, err
	}
	checksum := sha256.New()
	dst := limitedStream{writer: io.MultiWriter(snapshot, checksum)}
	at := time.Now().UTC()
	streamErr := stream.Stream(ctx, server, backupScript, []string{server.SystemID}, nil, &dst)
	if err := errors.Join(streamErr, snapshot.Sync(), snapshot.Close()); err != nil {
		return Backup{}, err
	}
	if dst.written < 1024 {
		return Backup{}, errors.New("snapshot is empty or truncated")
	}
	b := Backup{
		Site: s.Plan.Site, Fleet: s.Plan.ID, ClusterUID: uid, Server: server.Name, ServerID: server.SystemID,
		Version: cluster[server.Name].Status.NodeInfo.KubeletVersion, SHA256: hex.EncodeToString(checksum.Sum(nil)),
		Bytes: dst.written, CapturedAt: at,
	}
	after, err := s.kubeUIDAt(ctx, server, "namespace", "", "kube-system")
	if err != nil || after != uid {
		return Backup{}, errors.New("cluster identity changed during snapshot")
	}
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return Backup{}, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "manifest.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return Backup{}, err
	}
	_, err = f.Write(data)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return Backup{}, err
	}
	committed = true
	return b, nil
}

func ReadBackup(p Plan, dir string) (Backup, *os.File, error) {
	var b Backup
	if err := privateDirectory(dir); err != nil {
		return b, nil, err
	}
	data, err := privateFile(filepath.Join(dir, "manifest.json"), 8<<10)
	if err != nil || json.Unmarshal(data, &b) != nil ||
		!b.validFor(p) {
		return b, nil, errors.New("backup manifest missing or does not match fleet")
	}
	path := filepath.Join(dir, "snapshot")
	info, err := os.Lstat(path)
	if err != nil || info.Mode().Perm()&0077 != 0 || !info.Mode().IsRegular() || info.Size() != b.Bytes {
		return b, nil, errors.New("invalid backup snapshot mode or size")
	}
	body, err := os.Open(path)
	if err != nil {
		return b, nil, err
	}
	current, err := body.Stat()
	if err != nil || !os.SameFile(info, current) {
		_ = body.Close()
		return b, nil, errors.New("backup snapshot was replaced")
	}
	sum := sha256.New()
	size, err := io.Copy(sum, io.LimitReader(body, b.Bytes+1))
	if err != nil || size != b.Bytes || hex.EncodeToString(sum.Sum(nil)) != b.SHA256 {
		_ = body.Close()
		return b, nil, errors.New("backup checksum mismatch")
	}
	if _, err := body.Seek(0, io.SeekStart); err != nil {
		_ = body.Close()
		return b, nil, err
	}
	return b, body, nil
}

func (b Backup) validFor(p Plan) bool {
	if p.ID != b.Fleet || p.Site != b.Site || !labelPattern.MatchString(b.ClusterUID) ||
		!versionPattern.MatchString(b.Version) || !shaPattern.MatchString(b.SHA256) ||
		b.Bytes < 1024 || b.Bytes > maxSnapshot || b.CapturedAt.IsZero() || time.Until(b.CapturedAt) > time.Minute {
		return false
	}
	for _, node := range p.Nodes[:3] {
		if node.Name == b.Server && node.SystemID == b.ServerID {
			return true
		}
	}
	return false
}

func privateDirectory(path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("backup path must be absolute")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("backup directory must be owner-only")
	}
	return nil
}

type limitedStream struct {
	writer  io.Writer
	written int64
}

func (w *limitedStream) Write(block []byte) (int, error) {
	if w.written+int64(len(block)) > maxSnapshot {
		return 0, errors.New("snapshot exceeded stream limit")
	}
	n, err := w.writer.Write(block)
	w.written += int64(n)
	return n, err
}

func (s Station) EscrowServerToken(ctx context.Context, server Node, destination string) error {
	if err := privateDirectory(filepath.Dir(destination)); err != nil {
		return err
	}
	token, err := s.Remote.Run(ctx, server, readSeedToken, []string{server.SystemID, "token"}, nil)
	if err != nil || len(token) < 16 || len(token) > 4096 {
		return errors.New("unable to read backup server token")
	}
	f, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(token)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return errors.Join(err, os.Remove(destination))
	}
	return nil
}
