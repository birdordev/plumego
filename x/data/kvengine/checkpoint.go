package kvengine

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
)

// Keep v1 snapshots and WALs byte-compatible. The sidecar binds the exact
// snapshot bytes (including compression) to the WAL rotation phase. An empty
// digest denotes no snapshot. CRC protects the metadata itself.
type snapshotDigest [sha256.Size]byte

type checkpoint struct {
	current snapshotDigest
	pending snapshotDigest
}

const checkpointSize = 4 + 2*sha256.Size + 4

func readCheckpoint(dir string) (checkpoint, error) {
	var c checkpoint
	f, err := os.Open(filepath.Join(dir, "snapshot.meta"))
	if errors.Is(err, os.ErrNotExist) {
		return c, nil // A legacy store or a new directory.
	}
	if err != nil {
		return c, err
	}
	defer func() { _ = f.Close() }()
	var data [checkpointSize + 1]byte
	n, err := io.ReadFull(f, data[:])
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return c, err
	}
	const end = checkpointSize - 4
	if n != checkpointSize || string(data[:4]) != "KVC1" || crc32.ChecksumIEEE(data[:end]) != binary.BigEndian.Uint32(data[end:]) {
		return c, fmt.Errorf("%w: invalid checkpoint metadata", ErrInvalidEntry)
	}
	copy(c.current[:], data[4:])
	copy(c.pending[:], data[4+sha256.Size:])
	if c == (checkpoint{}) {
		return c, fmt.Errorf("%w: empty checkpoint metadata", ErrInvalidEntry)
	}
	if _, err := os.Stat(filepath.Join(dir, "store.wal")); err != nil {
		return c, fmt.Errorf("%w: checkpoint WAL: %w", ErrInvalidEntry, err)
	}
	return c, nil
}

func (c checkpoint) publish(dir string) error {
	var data [checkpointSize]byte
	copy(data[:], "KVC1")
	copy(data[4:], c.current[:])
	copy(data[4+sha256.Size:], c.pending[:])
	const end = checkpointSize - 4
	binary.BigEndian.PutUint32(data[end:], crc32.ChecksumIEEE(data[:end]))
	tmp := filepath.Join(dir, ".checkpoint-"+rand.Text())
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp) }()
	if _, err = f.Write(data[:]); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = os.Rename(tmp, filepath.Join(dir, "snapshot.meta")); err != nil {
		return err
	}
	return syncDataDir(dir)
}

// No later write can be accepted between preparing the checkpoint and
// committing it. A failure after either rename requires recovery on reopen.
func (kv *KVStore) publishSnapshot(tmp, path string, next snapshotDigest) error {
	dir := kv.opts.DataDir
	if err := (checkpoint{current: kv.snapshotHash, pending: next}).publish(dir); err != nil {
		return fmt.Errorf("prepare checkpoint: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("replace snapshot: %w", err)
	}
	if err := syncDataDir(dir); err != nil {
		return fmt.Errorf("sync snapshot directory: %w", err)
	}
	if err := kv.resetWAL(); err != nil {
		return err
	}
	if err := (checkpoint{current: next}).publish(dir); err != nil {
		return fmt.Errorf("commit checkpoint: %w", err)
	}
	kv.snapshotHash = next
	return nil
}

// Validate before decoding variable-length fields or modifying the WAL.
func (kv *KVStore) verifySnapshot(f *os.File, c checkpoint) error {
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	copy(kv.snapshotHash[:], h.Sum(nil))
	if c != (checkpoint{}) && kv.snapshotHash != c.current && kv.snapshotHash != c.pending {
		return fmt.Errorf("%w: snapshot checksum mismatch", ErrInvalidEntry)
	}
	return nil
}

// A matching pending snapshot already contains the complete pre-rotation
// WAL. Replaying it would resurrect evicted keys. Read-only opens never repair.
func (kv *KVStore) recoverCheckpoint(c checkpoint) error {
	if c.pending == (snapshotDigest{}) {
		return kv.replayWAL()
	}
	dir := kv.opts.DataDir
	if kv.snapshotHash == c.pending {
		if kv.opts.ReadOnly {
			return nil
		}
		if err := syncDataDir(dir); err != nil {
			return err
		}
		f, err := os.OpenFile(filepath.Join(dir, "store.wal"), os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		if err = f.Truncate(0); err == nil {
			err = f.Sync()
		}
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
	} else if err := kv.replayWAL(); err != nil {
		return err
	}
	if kv.opts.ReadOnly {
		return nil
	}
	if kv.snapshotHash == (snapshotDigest{}) {
		if err := os.Remove(filepath.Join(dir, "snapshot.meta")); err != nil {
			return err
		}
		return syncDataDir(dir)
	}
	return (checkpoint{current: kv.snapshotHash}).publish(dir)
}
