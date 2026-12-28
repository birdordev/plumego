package kvengine

import (
	"bufio"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"time"
)

const (
	opSet    byte = 1
	opDelete byte = 2
)

// WALEntry represents a Write-Ahead Log entry
type WALEntry struct {
	Op       byte      `json:"op"`
	Key      string    `json:"key"`
	Value    []byte    `json:"value,omitempty"`
	ExpireAt time.Time `json:"expire_at,omitempty"`
	Version  int64     `json:"version"`
	CRC      uint32    `json:"crc"`
}

// WALSyncMode controls when acknowledged WAL writes are flushed to durable storage.
type WALSyncMode string

const (
	// WALSyncImmediate flushes and fsyncs each WAL entry before acknowledging writes.
	WALSyncImmediate WALSyncMode = "immediate"
	// WALSyncInterval relies on the background flusher and close path for fsync.
	WALSyncInterval WALSyncMode = "interval"
)

type walStorage interface {
	io.WriteCloser
	Sync() error
	Truncate(int64) error
}

// initWAL initializes the Write-Ahead Log
func (kv *KVStore) initWAL() error {
	walPath := filepath.Join(kv.opts.DataDir, "store.wal")

	file, err := os.OpenFile(walPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return fmt.Errorf("failed to open WAL: %w", err)
	}

	info, err := file.Stat()
	if err != nil {
		return errors.Join(err, file.Close())
	}
	if err := syncDataDir(kv.opts.DataDir); err != nil {
		return errors.Join(fmt.Errorf("sync WAL directory: %w", err), file.Close())
	}
	kv.walSynced = info.Size()
	atomic.StoreInt64(&kv.walSize, kv.walSynced)
	kv.walFile = file
	kv.walWriter = bufio.NewWriter(file)
	return nil
}

// walFlusher handles periodic WAL flushing to disk
func (kv *KVStore) walFlusher() {
	ticker := time.NewTicker(kv.opts.FlushInterval)
	defer ticker.Stop()
	defer kv.wg.Done()

	for {
		select {
		case <-ticker.C:
			if err := kv.flushWAL(); err != nil {
				return // Already latched for writers and Close.
			}
		case <-kv.ctx.Done():
			return
		}
	}
}

func (kv *KVStore) writeWALEntry(entry WALEntry) error {
	kv.walMutex.Lock()
	defer kv.walMutex.Unlock()

	if kv.walErr != nil {
		return kv.walErr
	}
	data, err := kv.encodeWALEntry(entry)
	if err != nil {
		return err
	}

	if kv.walSeparator {
		data = append([]byte{'\n'}, data...)
	}
	n, err := kv.walWriter.Write(data)
	if err != nil {
		return kv.abortWALLocked(err)
	}
	if n != len(data) {
		return kv.abortWALLocked(io.ErrShortWrite)
	}
	kv.walDirty = true
	atomic.AddInt64(&kv.walSize, int64(n))
	if kv.opts.WALSyncMode == WALSyncImmediate {
		if err := kv.flushWALLocked(); err != nil {
			return err
		}
	}
	kv.walSeparator = false
	return nil
}

// Discard both the buffered suffix and any bytes already appended. Interval
// writes may already be visible to readers, so never resume after losing a batch.
func (kv *KVStore) abortWALLocked(cause error) error {
	kv.walWriter.Reset(kv.walFile)
	kv.walDirty = false
	err := kv.walFile.Truncate(kv.walSynced)
	if err == nil {
		atomic.StoreInt64(&kv.walSize, kv.walSynced)
		err = kv.walFile.Sync()
	}
	if err != nil {
		cause = errors.Join(cause, fmt.Errorf("rollback WAL: %w", err))
	}
	if err != nil || kv.opts.WALSyncMode == WALSyncInterval {
		kv.walErr = cause
	}
	return cause
}

func (kv *KVStore) flushWAL() error {
	kv.walMutex.Lock()
	defer kv.walMutex.Unlock()
	return kv.flushWALLocked()
}

func (kv *KVStore) flushWALLocked() error {
	if kv.walErr != nil || !kv.walDirty {
		return kv.walErr
	}
	if err := kv.walWriter.Flush(); err != nil {
		return kv.abortWALLocked(err)
	}
	if err := kv.walFile.Sync(); err != nil {
		return kv.abortWALLocked(err)
	}
	kv.walSynced = atomic.LoadInt64(&kv.walSize)
	kv.walDirty = false
	return nil
}

// Snapshot holds opsMu and has already flushed the WAL before publication.
// Keep the append descriptor open so a failed rotation cannot orphan the writer.
func (kv *KVStore) resetWAL() error {
	kv.walMutex.Lock()
	defer kv.walMutex.Unlock()
	if err := kv.walFile.Truncate(0); err != nil {
		kv.walErr = fmt.Errorf("reset WAL: %w", err)
		return kv.walErr
	}
	kv.walSynced = 0
	atomic.StoreInt64(&kv.walSize, 0)
	if err := kv.walFile.Sync(); err != nil {
		kv.walErr = fmt.Errorf("sync reset WAL: %w", err)
		return kv.walErr
	}
	kv.walSeparator = false
	kv.walSerializer = kv.serializer
	return nil
}

func (kv *KVStore) replayWAL() error {
	walPath := filepath.Join(kv.opts.DataDir, "store.wal")

	file, err := os.Open(walPath)
	if os.IsNotExist(err) {
		return nil // No WAL exists
	}
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	stat, err := file.Stat()
	if err != nil {
		return err
	}
	if stat.Size() == 0 {
		return nil
	}

	// Auto-detect WAL format if enabled
	serializer := kv.serializer
	if kv.opts.AutoDetectMode == AutoDetectEnabled {
		format, detectErr := DetectWALFormat(file)
		if detectErr != nil {
			return fmt.Errorf("%w: detect WAL: %w", ErrInvalidEntry, detectErr)
		}
		serializer = GetSerializer(format)
		// Never append a different encoding to a nonempty log.
		kv.walSerializer = serializer
	}

	if serializer.Format() == FormatJSON {
		var last [1]byte
		if _, err := file.ReadAt(last[:], stat.Size()-1); err != nil {
			return err
		}
		kv.walSeparator = last[0] != '\n'
	}
	reader := bufio.NewReader(file)

	for {
		entry, err := serializer.DecodeWALEntry(reader)
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("%w: decode WAL: %w", ErrInvalidEntry, err)
		}

		if !kv.validateWALEntry(*entry) {
			return fmt.Errorf("%w: CRC mismatch", ErrInvalidEntry)
		}

		kv.version = max(kv.version, entry.Version)
		switch entry.Op {
		case opSet:
			kv.restoreEntry(&Entry{
				Key:      entry.Key,
				Value:    entry.Value,
				ExpireAt: entry.ExpireAt,
				Version:  entry.Version,
			})

		case opDelete:
			kv.removeRestoredEntry(entry.Key)
		default:
			return fmt.Errorf("%w: unsupported operation", ErrInvalidEntry)
		}
	}

	return nil
}

// restoreEntry applies the current cache budget without changing the persisted data.
func (kv *KVStore) restoreEntry(entry *Entry) {
	kv.version = max(kv.version, entry.Version)
	entry.Size = int64(len(entry.Key)) + int64(len(entry.Value)) + 64
	maxMemory := int64(kv.opts.MaxMemoryMB) * 1024 * 1024
	if entry.Size > maxMemory {
		// A skipped replacement must still invalidate the previous value.
		kv.removeRestoredEntry(entry.Key)
		return
	}
	kv.putEntry(entry, maxMemory)
}

// removeRestoredEntry runs before the store is exposed or its workers start.
func (kv *KVStore) removeRestoredEntry(key string) {
	shard := kv.getShard(key)
	if entry := shard.data[key]; entry != nil {
		kv.deleteFromShard(shard, key, entry)
	}
}

func (kv *KVStore) encodeWALEntry(entry WALEntry) ([]byte, error) {
	return kv.walSerializer.EncodeWALEntry(entry)
}

func (kv *KVStore) calculateCRC(entry WALEntry) uint32 {
	// The CRC covers the historical decimal/hex representation.
	if len(entry.Value) < 4<<10 {
		data := fmt.Sprintf("%d\x00%s\x00%x\x00%d\x00%d", entry.Op, entry.Key, entry.Value, entry.ExpireAt.UnixNano(), entry.Version)
		return crc32.ChecksumIEEE([]byte(data))
	}
	var numbers [48]byte
	head := append(strconv.AppendUint(numbers[:0], uint64(entry.Op), 10), 0)
	crc := crc32.Update(0, crc32.IEEETable, head)
	crc = crc32.Update(crc, crc32.IEEETable, []byte(entry.Key))
	crc = crc32.Update(crc, crc32.IEEETable, []byte{0})
	var chunk [4096]byte
	for rest := entry.Value; len(rest) != 0; {
		n := min(len(rest), len(chunk)/2)
		encoded := hex.Encode(chunk[:], rest[:n])
		crc = crc32.Update(crc, crc32.IEEETable, chunk[:encoded])
		rest = rest[n:]
	}
	tail := strconv.AppendInt(append(numbers[:0], 0), entry.ExpireAt.UnixNano(), 10)
	tail = strconv.AppendInt(append(tail, 0), entry.Version, 10)
	return crc32.Update(crc, crc32.IEEETable, tail)
}

func (kv *KVStore) validateWALEntry(entry WALEntry) bool {
	expected := kv.calculateCRC(entry)
	return entry.CRC == expected
}

func (kv *KVStore) closeWAL() error {
	if kv.walFile == nil {
		return nil
	}
	var err error
	if flushErr := kv.flushWAL(); flushErr != nil {
		err = errors.Join(err, flushErr)
	}
	if closeErr := kv.walFile.Close(); closeErr != nil {
		err = errors.Join(err, closeErr)
	}
	return err
}
