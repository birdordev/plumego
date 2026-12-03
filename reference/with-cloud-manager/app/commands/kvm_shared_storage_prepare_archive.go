package commands

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
)

type sharedStorageDraft struct {
	archive   *os.Root
	root      *os.Root
	name      string
	directory os.FileInfo
	created   []string
}

func beginSharedStorageDraft(root *os.Root, name string) (*sharedStorageDraft, error) {
	if err := root.Mkdir(name, 0700); err != nil {
		return nil, errors.New("cannot create a new shared storage draft directory")
	}
	info, err := root.Lstat(name)
	if err != nil || !info.IsDir() {
		return nil, errors.New("cannot validate the new shared storage draft directory")
	}
	draft := &sharedStorageDraft{archive: root, name: name, directory: info}
	draft.root, err = root.OpenRoot(name)
	if err != nil {
		return nil, errors.Join(errors.New("cannot open the new shared storage draft directory"), draft.removeDirectory())
	}
	opened, err := draft.root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		return nil, errors.Join(errors.New("shared storage draft directory changed while opening"), draft.root.Close())
	}
	return draft, nil
}

func (d *sharedStorageDraft) write(name string, data []byte) (releaseArtifact, error) {
	file, err := d.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return releaseArtifact{}, errors.New("cannot create a shared storage draft artifact")
	}
	d.created = append(d.created, name)
	n, writeErr := file.Write(data)
	if writeErr == nil && n != len(data) {
		writeErr = io.ErrShortWrite
	}
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return releaseArtifact{}, err
	}
	return releaseArtifact{Path: path.Join(d.name, name), SHA256: releaseSHA256(data)}, nil
}

func (d *sharedStorageDraft) sync() error {
	directory, err := d.root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}

func (d *sharedStorageDraft) addWitnessEvents(trace *sharedStorageTrialTrace, events []selectedSharedStorageEvent) error {
	for _, selection := range events {
		event := selection.event
		if event.Action == "checkpoint" {
			if trace.CheckpointLog != nil {
				return errors.New("shared storage witness checkpoint is repeated")
			}
			ref, err := d.write("checkpoint.json", selection.raw)
			if err != nil {
				return err
			}
			trace.CheckpointLog, trace.DataBefore.At = &ref, event.At
			continue
		}
		ref, err := d.write(fmt.Sprintf("lock-%02d.json", len(trace.Locks)+1), selection.raw)
		if err != nil {
			return err
		}
		trace.Locks = append(trace.Locks, sharedStorageLockStep{sharedStorageObservedFile: sharedStorageObservedFile{At: event.At, File: ref},
			Host: event.Host, Action: event.Action, Outcome: event.Outcome, Witness: event.Witness})
	}
	if trace.CheckpointLog == nil {
		return errors.New("shared storage witness checkpoint is missing")
	}
	return nil
}

func (d *sharedStorageDraft) close(published bool) error {
	if published {
		return d.root.Close()
	}
	var result error
	for _, name := range d.created {
		if err := d.root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			result = errors.Join(result, errors.New("cannot remove a partial shared storage draft artifact"))
		}
	}
	return errors.Join(result, d.root.Close(), d.removeDirectory())
}

func (d *sharedStorageDraft) removeDirectory() error {
	current, err := d.archive.Lstat(d.name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !os.SameFile(current, d.directory) {
		return errors.New("shared storage draft directory changed before cleanup")
	}
	if err := d.archive.Remove(d.name); err != nil {
		return errors.New("cannot remove an incomplete shared storage draft directory")
	}
	return nil
}
