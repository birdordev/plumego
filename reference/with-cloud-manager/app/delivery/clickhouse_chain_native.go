package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func (p ClickHouseChainProfile) nativeIncrement(ctx context.Context, started string, chain ClickHouseChainIndex,
	stage string,
) (result ClickHouseChainPart, retErr error) {
	folder := chain.NativeRoot
	if !validUnitPath(folder) || p.nativeFiles(ctx, "/bin/mkdir", "-m", "0700", "--", folder).Run() != nil {
		return result, errClickHouseChain
	}
	files := make([]string, 0, len(chain.Parts)+1)
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		retErr = errors.Join(retErr, p.cleanupNativeChain(ctx, started, folder, files))
	}()
	var existing int64
	for _, part := range chain.Parts {
		zip := filepath.Join(folder, clickHouseChainZIP(part.ID))
		files = append(files, zip)
		if err := p.copyNativeChainBase(ctx, filepath.Join(stage, clickHouseChainZIP(part.ID)), zip, part.SHA256); err != nil {
			return result, err
		}
		existing += part.Bytes
	}
	latest := filepath.Join(folder, clickHouseChainZIP(p.BackupID))
	files = append(files, latest)
	query := fmt.Sprintf("BACKUP %s TO File('%s')", p.statementObject(), latest)
	if len(chain.Parts) > 0 {
		base := filepath.Join(folder, clickHouseChainZIP(chain.Parts[len(chain.Parts)-1].ID))
		query += fmt.Sprintf(" SETTINGS base_backup = File('%s')", base)
	}
	confirmation, err := p.client(ctx, query).Output()
	if err != nil || len(confirmation) > 8192 || !strings.HasSuffix(strings.TrimSpace(string(confirmation)), "\tBACKUP_CREATED") {
		return result, errors.New("ClickHouse native chain backup was not confirmed")
	}
	result, err = p.readNativeChainZIP(ctx, stage, latest, maxSnapshotBytes-existing)
	if err != nil {
		return result, err
	}
	current, err := p.incarnation(ctx)
	if err != nil || current != started {
		return result, errClickHouseChain
	}
	return result, nil
}

func (p ClickHouseChainProfile) copyNativeChainBase(ctx context.Context, source, destination, expected string) (retErr error) {
	file, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	write := p.docker(ctx, "exec", "-i", "--user", "clickhouse", p.ContainerID, "/bin/sh",
		"-ec", `umask 077; set -C; cat > "$1"`, "plumego", destination)
	write.Stdin = file
	if err := write.Run(); err != nil {
		return errors.Join(errClickHouseChain, err)
	}
	return p.verifyNativeChainZIP(ctx, destination, expected)
}

func (p ClickHouseChainProfile) verifyNativeChainZIP(ctx context.Context, destination, expected string) error {
	output, err := p.nativeFiles(ctx, "/usr/bin/sha256sum", "--", destination).Output()
	fields := strings.Fields(string(output))
	if err != nil || len(fields) != 2 || fields[0] != expected || fields[1] != destination {
		return errors.Join(errClickHouseChain, err)
	}
	return nil
}

func (p ClickHouseChainProfile) readNativeChainZIP(ctx context.Context, stage, native string, maxBytes int64) (ClickHouseChainPart, error) {
	result := ClickHouseChainPart{ID: p.BackupID}
	if maxBytes <= 0 {
		return result, errSnapshotQuota
	}
	file, err := os.OpenFile(filepath.Join(stage, clickHouseChainZIP(p.BackupID)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return result, err
	}
	hash := sha256.New()
	stream := &snapshotWriter{ctx: ctx, dst: io.MultiWriter(file, hash), limit: maxBytes}
	read := p.nativeFiles(ctx, "/bin/cat", "--", native)
	read.Stdout = stream
	if err := errors.Join(read.Run(), file.Sync(), file.Close()); err != nil || stream.written < 1 {
		return result, errors.Join(errClickHouseChain, err)
	}
	result.Bytes = stream.written
	result.SHA256 = hex.EncodeToString(hash.Sum(nil))
	return result, nil
}

func (p ClickHouseChainProfile) cleanupNativeChain(ctx context.Context, started, folder string, files []string) error {
	current, err := p.incarnation(ctx)
	if err != nil || current != started {
		return errors.Join(errors.New("ClickHouse chain staging directory requires site cleanup"), err)
	}
	var removeErr error
	if len(files) != 0 {
		if err := p.nativeFiles(ctx, append([]string{"/bin/rm", "-f", "--"}, files...)...).Run(); err != nil {
			removeErr = errors.Join(errors.New("ClickHouse temporary chain archives could not be removed"), err)
		}
	}
	if err := p.nativeFiles(ctx, "/bin/rmdir", "--", folder).Run(); err != nil {
		return errors.Join(removeErr, errors.New("ClickHouse chain staging directory could not be removed"), err)
	}
	return removeErr
}

func (p ClickHouseChainProfile) nativeFiles(ctx context.Context, args ...string) *exec.Cmd {
	return p.docker(ctx, append([]string{"exec", "--user", "clickhouse", p.ContainerID}, args...)...)
}
