package delivery

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
)

func QuarantineSiteFile(ctx context.Context, config, vault, id, path, digest string) (_ IntegrityQuarantineReceipt, retErr error) {
	q, err := openIntegrityQuarantine(ctx, config, vault)
	if err != nil {
		return IntegrityQuarantineReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, q.close()) }()
	if !namePattern.MatchString(id) || !q.covered(path) || !hexDigestPattern.MatchString(digest) {
		return IntegrityQuarantineReceipt{}, errIntegrityQuarantine
	}
	record, err := q.load(id)
	resume := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return IntegrityQuarantineReceipt{}, err
	}
	if resume && (record.Path != path || record.SHA256 != digest) {
		return IntegrityQuarantineReceipt{}, errIntegrityQuarantine
	}
	payload := id + ".payload"
	_, err = q.vault.Lstat(payload)
	if err == nil {
		if !resume {
			return IntegrityQuarantineReceipt{}, errIntegrityQuarantine
		}
		return q.finish(ctx, record, true)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return IntegrityQuarantineReceipt{}, err
	}
	sealed, err := q.sealed(id)
	if err != nil {
		return IntegrityQuarantineReceipt{}, err
	}
	if sealed {
		receipt := record.IntegrityQuarantineReceipt
		receipt.State = "unverified"
		return receipt, errIntegrityQuarantine
	}

	source, err := q.source(path)
	if err != nil {
		return IntegrityQuarantineReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, source.Close()) }()
	name := filepath.Base(path)
	file, info, identity, err := q.file(ctx, source, name, digest)
	if err != nil {
		return IntegrityQuarantineReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	if resume {
		if record.Identity != identity || record.Bytes != info.Size() || record.Mode != uint32(info.Mode().Perm()) {
			return IntegrityQuarantineReceipt{}, errIntegrityQuarantine
		}
	} else {
		record = newQuarantineRecord(q.scope, id, path, digest, identity, info)
		if err := q.prepare(record); err != nil {
			return IntegrityQuarantineReceipt{}, err
		}
	}
	if err := verifyQuarantineEntry(source, name, info); err != nil {
		return record.IntegrityQuarantineReceipt, err
	}
	if err := ctx.Err(); err != nil {
		return record.IntegrityQuarantineReceipt, err
	}
	if err := q.parent.Rename(filepath.FromSlash(q.sourcePath(path)), filepath.Join(filepath.Base(q.vaultPath), payload)); err != nil {
		return record.IntegrityQuarantineReceipt, err
	}
	return q.finish(ctx, record, true)
}

func ReadSiteQuarantine(ctx context.Context, config, vault, id string) (_ IntegrityQuarantineReceipt, retErr error) {
	q, err := openIntegrityQuarantine(ctx, config, vault)
	if err != nil {
		return IntegrityQuarantineReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, q.close()) }()
	record, err := q.load(id)
	if err != nil {
		return IntegrityQuarantineReceipt{}, err
	}
	return q.finish(ctx, record, false)
}

func (q *integrityQuarantine) finish(ctx context.Context, record integrityQuarantineRecord, seal bool) (_ IntegrityQuarantineReceipt, retErr error) {
	receipt := record.IntegrityQuarantineReceipt
	sealed, err := q.sealed(receipt.ID)
	if err != nil {
		return receipt, err
	}
	name := receipt.ID + ".payload"
	file, info, identity, err := q.file(ctx, q.vault, name, receipt.SHA256)
	if errors.Is(err, os.ErrNotExist) && !seal && !sealed {
		receipt.State = "prepared"
		return receipt, nil
	}
	if err != nil {
		receipt.State = "unverified"
		return receipt, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	if record.Identity != identity || info.Size() != receipt.Bytes {
		receipt.State = "unverified"
		return receipt, errIntegrityQuarantine
	}
	receipt.State = "staged"
	if seal {
		if info.Mode() != 0600 {
			if err := file.Chmod(0600); err != nil {
				return receipt, err
			}
		}
		if err := errors.Join(file.Sync(), syncWorkspaceFolder(q.vault)); err != nil {
			return receipt, err
		}
	} else if !sealed || info.Mode() != 0600 {
		return receipt, nil
	}
	source, err := q.source(receipt.Path)
	if err != nil {
		return receipt, err
	}
	defer func() { retErr = errors.Join(retErr, source.Close()) }()
	if seal {
		if err := syncWorkspaceFolder(source); err != nil {
			return receipt, err
		}
		if !sealed {
			if err := publishSiteContent(q.vault, receipt.ID+".sealed", []byte("sealed\n")); err != nil {
				return receipt, err
			}
		}
	}
	switch _, err := source.Lstat(filepath.Base(receipt.Path)); {
	case errors.Is(err, os.ErrNotExist):
		receipt.State = "isolated"
		return receipt, nil
	case err != nil:
		return receipt, err
	default:
		receipt.State = "source_present"
		if seal {
			return receipt, errIntegrityQuarantine
		}
		return receipt, nil
	}
}

func ExportSiteQuarantine(ctx context.Context, config, vault, id, reviewPath string) (_ IntegrityQuarantineReceipt, retErr error) {
	q, err := openIntegrityQuarantine(ctx, config, vault)
	if err != nil {
		return IntegrityQuarantineReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, q.close()) }()
	record, err := q.load(id)
	if err != nil {
		return IntegrityQuarantineReceipt{}, err
	}
	sealed, err := q.sealed(id)
	if err != nil {
		return IntegrityQuarantineReceipt{}, err
	}
	if !sealed {
		return IntegrityQuarantineReceipt{}, errIntegrityQuarantine
	}
	if err := privateDirectory(reviewPath); err != nil {
		return IntegrityQuarantineReceipt{}, err
	}
	reviewPath, err = filepath.EvalSymlinks(reviewPath)
	if err != nil || !disjointSnapshotLocations(q.rootPath, reviewPath) || !disjointSnapshotLocations(q.vaultPath, reviewPath) {
		return IntegrityQuarantineReceipt{}, errIntegrityQuarantine
	}
	review, err := os.OpenRoot(reviewPath)
	if err != nil {
		return IntegrityQuarantineReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, review.Close()) }()
	reviewInfo, err := review.Stat(".")
	if err != nil {
		return IntegrityQuarantineReceipt{}, err
	}
	if !quarantineOperatorOwns(reviewInfo) || reviewInfo.Mode().Perm()&0077 != 0 {
		return IntegrityQuarantineReceipt{}, errIntegrityQuarantine
	}
	name := id + ".payload"
	file, info, identity, err := q.file(ctx, q.vault, name, record.SHA256)
	if err != nil {
		return IntegrityQuarantineReceipt{}, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	if record.Identity != identity || record.Bytes != info.Size() || info.Mode() != 0600 {
		return IntegrityQuarantineReceipt{}, errIntegrityQuarantine
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return IntegrityQuarantineReceipt{}, err
	}
	if err := verifyReviewDestination(review, name, true); err != nil {
		return IntegrityQuarantineReceipt{}, err
	}
	if _, _, err := writeWorkspaceCopy(ctx, file, info, review, name, record.SHA256); err != nil {
		return IntegrityQuarantineReceipt{}, err
	}
	if err := verifyReviewDestination(review, name, false); err != nil {
		return IntegrityQuarantineReceipt{}, err
	}
	receipt := record.IntegrityQuarantineReceipt
	receipt.State = "exported"
	return receipt, nil
}

func verifyReviewDestination(review *os.Root, name string, optional bool) error {
	info, err := review.Lstat(name)
	if optional && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode() != 0600 || !singleQuarantineLink(info) || !quarantineOperatorOwns(info) {
		return errIntegrityQuarantine
	}
	return nil
}
