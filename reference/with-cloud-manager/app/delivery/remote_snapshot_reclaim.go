package delivery

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"time"
)

func ApplyRemoteSnapshotRetention(ctx context.Context, profile, policy, fingerprint string, now time.Time) (result RemoteRetentionResult, retErr error) {
	if !hexDigestPattern.MatchString(fingerprint) {
		return result, errors.New("remote snapshot retention requires a preview digest")
	}
	session, err := openRemoteRetention(ctx, profile, policy)
	if err != nil {
		return result, err
	}
	defer func() { retErr = errors.Join(retErr, session.repo.closeChecked()) }()
	plan, err := session.plan(ctx, now)
	if err != nil {
		return result, err
	}
	if plan.SHA256 != fingerprint {
		return result, errRemoteRetentionStale
	}
	if len(plan.UnresolvedProtected) != 0 {
		return result, errRemoteProtectionUnverified
	}
	result = RemoteRetentionResult{PlanSHA256: fingerprint, Reclaimed: []RemoteRetirementRef{}}
	for _, entries := range [][]SnapshotRetentionEntry{plan.Pending, plan.Remove} {
		for _, item := range entries {
			key := remoteSnapshotKey{id: item.ID, checksum: item.ManifestSHA256}
			if err := session.reclaim(ctx, key); err != nil {
				return result, err
			}
			result.Reclaimed = append(result.Reclaimed, RemoteRetirementRef{key.id, key.checksum})
		}
	}
	return result, nil
}

func (s remoteRetentionSession) reclaim(ctx context.Context, key remoteSnapshotKey) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.checkConfig(); err != nil {
		return err
	}
	t := s.transfer
	t.BackupID = key.id
	objects, err := t.listRemoteObjects(ctx, true)
	if err != nil {
		return err
	}
	files := objects[key]
	if _, err := t.remoteRetentionCandidate(ctx, key, files); err != nil {
		return err
	}
	if !files.retirement {
		manifest, _, err := t.fetchManifest(ctx, key.checksum)
		if err != nil {
			return err
		}
		if err := t.publishRetirement(ctx, key.checksum, manifest); err != nil {
			return err
		}
	}
	if files.manifest {
		if err := t.deleteRemoteSnapshotObject(ctx, key.checksum, "manifest.json"); err != nil {
			return err
		}
	}
	objects, err = t.listRemoteObjects(ctx, true)
	if err != nil {
		return err
	}
	if objects[key].manifest || !objects[key].retirement {
		return errRemoteRetirementPending
	}
	if objects[key].payload {
		if err := t.deleteRemoteSnapshotObject(ctx, key.checksum, "payload"); err != nil {
			return err
		}
	}
	objects, err = t.listRemoteObjects(ctx, true)
	if err != nil {
		return err
	}
	if objects[key].manifest || objects[key].payload || !objects[key].retirement {
		return errRemoteRetirementPending
	}
	return t.deleteRemoteSnapshotObject(ctx, key.checksum, remoteRetirementFile)
}

func (t SnapshotTransfer) publishRetirement(ctx context.Context, digest string, manifest []byte) (retErr error) {
	temp, err := os.CreateTemp(t.Repository, ".snapshot-remote-retirement-")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer func() { retErr = errors.Join(retErr, os.Remove(name)) }()
	_, writeErr := temp.Write(manifest)
	if err := errors.Join(writeErr, temp.Close()); err != nil {
		return err
	}
	remote := t.remotePath(digest, remoteRetirementFile)
	runErr := t.run(ctx, "--immutable", "copyto", name, remote).Run()
	record, _, err := t.fetchRemoteManifest(ctx, digest, remoteRetirementFile)
	if err == nil && bytes.Equal(record, manifest) {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if runErr != nil {
		return errRemoteRetirementPending
	}
	return errSnapshotTransfer
}

func (t SnapshotTransfer) deleteRemoteSnapshotObject(ctx context.Context, digest, name string) error {
	err := t.run(ctx, "deletefile", t.remotePath(digest, name)).Run()
	var exit *exec.ExitError
	if err == nil || errors.As(err, &exit) && exit.ExitCode() == 4 {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errRemoteRetirementPending
}
