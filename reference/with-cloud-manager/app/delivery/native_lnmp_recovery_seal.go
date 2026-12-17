package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"
)

const nativeRecoverySealEntries = 200_000

func (d siteRecoveryDrill) publishNative(ctx context.Context, stage, operation, expectedTree string, authorize func(context.Context) error,
) (_ SiteRecoveryDrillReport, retErr error) {
	root, err := os.OpenRoot(stage)
	if err != nil {
		return SiteRecoveryDrillReport{}, restorePhase("seal", err)
	}
	defer func() { retErr = errors.Join(retErr, restorePhase("seal_close", root.Close())) }()
	tree := make(recoveryFileTree)
	seal, err := nativeRecoverySeal(ctx, root, true, tree)
	if err != nil {
		return SiteRecoveryDrillReport{}, restorePhase("seal", err)
	}
	website, err := tree.digest(d.fileSpec().domain)
	if err != nil || website != expectedTree {
		return SiteRecoveryDrillReport{}, restorePhase("website", errors.Join(errRecoveryDrill, err))
	}
	report, err := d.report(operation, time.Now().UTC())
	if err != nil {
		return SiteRecoveryDrillReport{}, restorePhase("receipt", err)
	}
	report.DatabaseSHA256 = seal
	report.Format, report.TreeSHA256 = siteRecoveryTreeFormat, website
	raw, err := json.Marshal(report)
	if err != nil {
		return SiteRecoveryDrillReport{}, restorePhase("receipt", err)
	}
	if err := publishSiteContent(root, recoveryDrillReportFile, raw); err != nil {
		return SiteRecoveryDrillReport{}, restorePhase("receipt", err)
	}
	p := d.profile
	repo, err := openRecoveryRepository(ctx, p.Repository)
	if err != nil {
		return SiteRecoveryDrillReport{}, restorePhase("recovery_point", err)
	}
	defer func() { retErr = errors.Join(retErr, restorePhase("repository_close", repo.closeChecked())) }()
	if _, err := repo.lookupRecoveryPoint(p.PointID, p.PointSHA256); err != nil {
		return SiteRecoveryDrillReport{}, restorePhase("recovery_point", err)
	}
	if err := authorize(ctx); err != nil {
		return SiteRecoveryDrillReport{}, restorePhase("authorization", err)
	}
	if err := publishSnapshotDirectory(stage, p.Destination); err != nil {
		return SiteRecoveryDrillReport{}, restorePhase("publish", err)
	}
	return report, nil
}

func (d siteRecoveryDrill) reviewNative(ctx context.Context, operation string) (_ SiteRecoveryDrillReport, retErr error) {
	path := d.profile.Destination
	if !canonicalPrivateRecoveryDir(path) {
		return SiteRecoveryDrillReport{}, errRecoveryDrill
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return SiteRecoveryDrillReport{}, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	raw, err := readSiteDestination(root, recoveryDrillReportFile)
	if err != nil {
		return SiteRecoveryDrillReport{}, err
	}
	var report SiteRecoveryDrillReport
	if err := decodeSiteJSON(raw, &report); err != nil || !report.ValidMeasurements() {
		return SiteRecoveryDrillReport{}, errors.Join(errRecoveryDrill, err)
	}
	expected, err := d.report(operation, report.ReadBackAt.UTC())
	if err != nil {
		return SiteRecoveryDrillReport{}, err
	}
	var tree recoveryFileTree
	if report.Format == siteRecoveryTreeFormat {
		tree = make(recoveryFileTree)
	}
	expected.DatabaseSHA256, err = nativeRecoverySeal(ctx, root, false, tree)
	if err == nil && tree != nil {
		expected.Format = siteRecoveryTreeFormat
		expected.TreeSHA256, err = tree.digest(d.fileSpec().domain)
	}
	if err != nil || expected != report {
		return SiteRecoveryDrillReport{}, errors.Join(errRecoveryDrill, err)
	}
	return report, nil
}

func nativeRecoverySeal(ctx context.Context, root *os.Root, durable bool, tree recoveryFileTree) (string, error) {
	for _, dir := range [...]string{"data", "website", "socket"} {
		info, err := root.Lstat(dir)
		if err != nil || !info.IsDir() {
			return "", errors.Join(errRecoveryDrill, err)
		}
	}
	sockets, err := fs.ReadDir(root.FS(), "socket")
	if err != nil || len(sockets) != 0 {
		return "", errors.Join(errRecoveryDrill, err)
	}
	hash := sha256.New()
	var directories []string
	remaining := 3 * maxSnapshotBytes
	count := 0
	err = fs.WalkDir(root.FS(), ".", func(rel string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if rel == recoveryDrillReportFile {
			if !entry.Type().IsRegular() {
				return errRecoveryDrill
			}
			return nil
		}
		count++
		if count > nativeRecoverySealEntries {
			return errRecoveryDrill
		}
		info, err := entry.Info()
		if err != nil || info.Mode().Perm()&0022 != 0 || info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
			return errors.Join(errRecoveryDrill, err)
		}
		var digest string
		switch {
		case info.IsDir():
			if durable {
				directories = append(directories, rel)
			}
		case info.Mode().IsRegular() && info.Size() <= remaining:
			remaining -= info.Size()
			digest, err = hashNativeRecoveryFile(ctx, root, rel, info, durable)
			if err != nil {
				return err
			}
		default:
			return errRecoveryDrill
		}
		// 复用封存时读出的文件摘要，避免再次遍历网站。
		if name, ok := strings.CutPrefix(rel, "website/"); ok && tree != nil {
			item := recoveryFileEntry{directory: info.IsDir(), digest: digest}
			if !item.directory {
				item.size = info.Size()
			}
			tree[name] = item
		}
		_, err = fmt.Fprintf(hash, "%q\x00%o\x00%s\n", rel, info.Mode(), digest)
		return err
	})
	if err != nil {
		return "", err
	}
	for i := len(directories) - 1; i >= 0; i-- {
		dir, err := root.Open(directories[i])
		if err != nil {
			return "", err
		}
		if err := errors.Join(dir.Sync(), dir.Close()); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func hashNativeRecoveryFile(ctx context.Context, root *os.Root, name string, before os.FileInfo, durable bool) (_ string, retErr error) {
	file, err := openWorkspaceReadOnly(root, name)
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	current, err := file.Stat()
	revision := workspaceRangeRevision(before)
	if err != nil || revision == "" || !os.SameFile(before, current) || revision != workspaceRangeRevision(current) {
		return "", errors.Join(errRecoveryDrill, err)
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(workspaceCopyReader{ctx: ctx, source: file}, before.Size()+1))
	after, statErr := root.Lstat(name)
	if err != nil || statErr != nil || n != before.Size() || !os.SameFile(before, after) || revision != workspaceRangeRevision(after) {
		return "", errors.Join(errRecoveryDrill, err, statErr)
	}
	if durable {
		if err := file.Sync(); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
