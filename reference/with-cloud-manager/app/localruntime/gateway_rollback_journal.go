package localruntime

import (
	"crypto/rand"
	"errors"
	"io"
	"os"
	"strings"
)

type gatewayRollbackJournal struct {
	root *os.Root
	key  string
	plan string
}

func (j *operationJournal) gatewayRollback(scope string, op Operation) gatewayRollbackJournal {
	return gatewayRollbackJournal{root: j.root, plan: op.Plan.SHA256,
		key: "gateway-rollback-" + digest([]byte(scope+"\x00"+op.ID))}
}

func (j gatewayRollbackJournal) read() (string, bool, error) {
	pending, err := j.readFile(j.key)
	if err != nil {
		return "", false, err
	}
	final, err := j.readFile(j.key + ".verified")
	if err != nil {
		return "", false, err
	}
	if final != "" && final != pending {
		return "", false, errJournal
	}
	return pending, final != "", nil
}

func (j gatewayRollbackJournal) readFile(name string) (_ string, retErr error) {
	info, err := j.root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	const size = 129
	if err != nil || !info.Mode().IsRegular() || !gatewayJournalRootOwned(info) || info.Mode().Perm()&0077 != 0 || info.Size() != size {
		return "", errJournal
	}
	file, err := j.root.Open(name)
	if err != nil {
		return "", errJournal
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return "", errJournal
	}
	raw, err := io.ReadAll(io.LimitReader(file, size+1))
	plan, previousSHA, found := strings.Cut(string(raw), "\n")
	if err != nil || !found || plan != j.plan || !validSHA(previousSHA) {
		return "", errJournal
	}
	return previousSHA, nil
}

func (j gatewayRollbackJournal) record(previousSHA string, verified bool) (retErr error) {
	if !validSHA(previousSHA) {
		return errJournal
	}
	name := j.key
	if verified {
		pending, err := j.readFile(j.key)
		if err != nil || pending != previousSHA {
			return errors.Join(errJournal, err)
		}
		name += ".verified"
	}
	stage := ".gateway-rollback-" + rand.Text()
	file, err := j.root.OpenFile(stage, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errJournal
	}
	defer func() { retErr = errors.Join(retErr, j.root.Remove(stage)) }()
	_, err = io.WriteString(file, j.plan+"\n"+previousSHA)
	if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := j.root.Link(stage, name); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		stored, err := j.readFile(name)
		if err != nil || stored != previousSHA {
			return errors.Join(errJournal, err)
		}
	}
	dir, err := j.root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
