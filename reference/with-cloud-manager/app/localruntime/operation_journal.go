package localruntime

import (
	"errors"
	"io"
	"os"
)

type operationJournal struct {
	root *os.Root
}

var errJournal = errors.New("local operation journal could not be verified")

func openOperationJournal(path string) (*operationJournal, error) {
	if !cleanAbsolute(path) {
		return nil, errJournal
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, errJournal
	}
	info, err := root.Stat(".")
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		_ = root.Close()
		return nil, errJournal
	}
	return &operationJournal{root: root}, nil
}

func (j *operationJournal) reserve(scope string, op Operation) (bool, error) {
	name := operationJournalRecord(scope, op.ID)
	f, err := j.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		return false, j.matchesRecord(name, op.Plan.SHA256)
	}
	if err != nil {
		return false, errJournal
	}
	_, writeErr := io.WriteString(f, op.Plan.SHA256)
	err = errors.Join(writeErr, f.Sync(), f.Close())
	if err != nil {
		return false, errJournal
	}
	dir, err := j.root.Open(".")
	if err != nil {
		return false, errJournal
	}
	if err := errors.Join(dir.Sync(), dir.Close()); err != nil {
		return false, errJournal
	}
	return true, nil
}

func (j *operationJournal) verify(scope string, op Operation) error {
	return j.matchesRecord(operationJournalRecord(scope, op.ID), op.Plan.SHA256)
}

func operationJournalRecord(scope, operation string) string {
	return digest([]byte(scope + "\x00" + operation))
}

func (j *operationJournal) matchesRecord(name, fingerprint string) (retErr error) {
	info, err := j.root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() != 64 {
		return errJournal
	}
	f, err := j.root.Open(name)
	if err != nil {
		return errJournal
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return errJournal
	}
	data, err := io.ReadAll(io.LimitReader(f, 65))
	if err != nil || string(data) != fingerprint {
		return errJournal
	}
	return nil
}
