package kvengine

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

type faultWAL struct {
	walStorage
	writeErr, syncErr, truncateErr error
	short                          bool
}

func (f *faultWAL) Write(p []byte) (int, error) {
	if !f.short && f.writeErr == nil {
		return f.walStorage.Write(p)
	}
	n, err := f.walStorage.Write(p[:min(len(p), 4)])
	if err != nil {
		return n, err
	}
	f.short = false
	cause := f.writeErr
	f.writeErr = nil
	return n, cause
}

func (f *faultWAL) Sync() error {
	if err := f.syncErr; err != nil {
		f.syncErr = nil
		return err
	}
	return f.walStorage.Sync()
}

func (f *faultWAL) Truncate(n int64) error {
	if f.truncateErr != nil {
		return f.truncateErr
	}
	return f.walStorage.Truncate(n)
}

func openFaultStore(t *testing.T, opts Options) *KVStore {
	t.Helper()
	kv, err := NewKVStore(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kv.Close() })
	return kv
}

func injectFault(kv *KVStore, f *faultWAL) {
	kv.walMutex.Lock()
	defer kv.walMutex.Unlock()
	f.walStorage = kv.walFile
	kv.walFile = f
	kv.walWriter.Reset(f)
}

func TestWALRollbackAndRestart(t *testing.T) {
	for _, tt := range []struct {
		name  string
		fault faultWAL
		want  error
	}{
		{"disk full", faultWAL{writeErr: syscall.ENOSPC}, syscall.ENOSPC},
		{"short write", faultWAL{short: true}, io.ErrShortWrite},
		{"sync interrupted", faultWAL{syncErr: syscall.EIO}, syscall.EIO},
	} {
		t.Run(tt.name, func(t *testing.T) {
			opts := Options{DataDir: t.TempDir()}
			kv := openFaultStore(t, opts)
			if err := kv.Set("old", []byte("committed"), 0); err != nil {
				t.Fatal(err)
			}
			before := kv.GetStats().WALSize
			if err := kv.Close(); err != nil {
				t.Fatal(err)
			}
			opts.SerializerFormat = FormatJSON
			kv = openFaultStore(t, opts)
			injectFault(kv, &tt.fault)
			if err := kv.Delete("old"); !errors.Is(err, tt.want) {
				t.Fatalf("delete: %v", err)
			}
			if kv.GetStats().WALSize != before || !kv.Exists("old") {
				t.Fatal("failed delete changed committed state")
			}
			if err := kv.Set("new", []byte("retry"), 0); err != nil {
				t.Fatal(err)
			}
			if err := kv.Close(); err != nil {
				t.Fatal(err)
			}
			kv = openFaultStore(t, opts)
			for k, v := range map[string]string{"old": "committed", "new": "retry"} {
				if got, err := kv.Get(k); err != nil || string(got) != v {
					t.Fatalf("%s: %q %v", k, got, err)
				}
			}
		})
	}
}

func TestWALFailedRollbackStopsWrites(t *testing.T) {
	opts := Options{DataDir: t.TempDir()}
	kv := openFaultStore(t, opts)
	injectFault(kv, &faultWAL{writeErr: syscall.ENOSPC, truncateErr: syscall.EIO})
	for _, err := range []error{kv.Set("large", make([]byte, 8192), 0), kv.Set("other", nil, 0), kv.Snapshot(), kv.Close(), kv.Close()} {
		if !errors.Is(err, syscall.ENOSPC) || !errors.Is(err, syscall.EIO) {
			t.Fatalf("missing failure cause: %v", err)
		}
	}
	if _, err := NewKVStore(opts); !errors.Is(err, ErrInvalidEntry) {
		t.Fatalf("torn log accepted: %v", err)
	}
}

func TestIntervalFailureCannotPublishSnapshot(t *testing.T) {
	opts := Options{DataDir: t.TempDir(), FlushInterval: time.Hour, WALSyncMode: WALSyncInterval}
	kv := openFaultStore(t, opts)
	if err := kv.Set("prior", nil, 0); err != nil {
		t.Fatal(err)
	}
	if err := kv.flushWAL(); err != nil {
		t.Fatal(err)
	}
	injectFault(kv, &faultWAL{writeErr: syscall.ENOSPC})
	if err := kv.Set("pending", nil, 0); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{kv.flushWAL(), kv.Set("later", nil, 0), kv.Snapshot(), kv.Close()} {
		if !errors.Is(err, syscall.ENOSPC) {
			t.Fatalf("missing interval error: %v", err)
		}
	}
	reopened := openFaultStore(t, opts)
	if !reopened.Exists("prior") || reopened.Exists("pending") || reopened.Exists("later") {
		t.Fatal("wrong recovery boundary")
	}
}

func TestBinaryTruncationAtEveryByte(t *testing.T) {
	s := BinarySerializer{}
	wal, err := s.EncodeWALEntry(WALEntry{Key: "k", Value: []byte("v")})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := s.EncodeEntry(&Entry{Key: "k", Value: []byte("v")})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < len(wal); i++ {
		if _, err := s.DecodeWALEntry(bufio.NewReader(bytes.NewReader(wal[:i]))); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("WAL %d: %v", i, err)
		}
	}
	for i := 1; i < len(snap); i++ {
		if _, err := s.DecodeEntry(bufio.NewReader(bytes.NewReader(snap[:i]))); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("snapshot %d: %v", i, err)
		}
	}
}

func TestInvalidOptionsDoNotCreateDirectories(t *testing.T) {
	for _, opts := range []Options{{CleanInterval: -1}, {FlushInterval: -1}, {CloseTimeout: -1}, {SerializerFormat: "unknown"}, {WALSyncMode: "unknown"}, {ShardCount: 1 << 30}, {ReadOnly: true}} {
		opts.DataDir = filepath.Join(t.TempDir(), "unused", "nested")
		want := os.ErrInvalid
		if opts.ReadOnly {
			want = os.ErrNotExist
		}
		if kv, err := NewKVStore(opts); !errors.Is(err, want) || kv != nil {
			t.Fatalf("options %+v: got %v, want %v", opts, err, want)
		}
		if _, err := os.Stat(opts.DataDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("directory created: %v", err)
		}
	}
}

type pausedSync struct {
	walStorage
	entered, resume chan struct{}
}

func (p *pausedSync) Sync() error {
	close(p.entered)
	<-p.resume
	return p.walStorage.Sync()
}

func TestCloseSettlesAdmittedWrite(t *testing.T) {
	opts := Options{DataDir: t.TempDir()}
	kv := openFaultStore(t, opts)
	kv.walMutex.Lock()
	paused := &pausedSync{kv.walFile, make(chan struct{}), make(chan struct{})}
	kv.walFile = paused
	kv.walMutex.Unlock()
	set := make(chan error, 1)
	go func() { set <- kv.Set("in-flight", []byte("ok"), 0) }()
	<-paused.entered
	stopped := make(chan error, 1)
	go func() { stopped <- kv.Close() }()
	<-kv.ctx.Done()
	close(paused.resume)
	if err := <-set; err != nil {
		t.Fatal(err)
	}
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if err := kv.Set("late", nil, 0); !errors.Is(err, ErrStoreClosed) {
		t.Fatalf("late write: %v", err)
	}
	if !openFaultStore(t, opts).Exists("in-flight") {
		t.Fatal("admitted write lost at shutdown")
	}
}

func TestSnapshotRotationFailureRequiresReopen(t *testing.T) {
	opts := Options{DataDir: t.TempDir()}
	kv := openFaultStore(t, opts)
	if err := kv.Set("key", []byte("value"), 0); err != nil {
		t.Fatal(err)
	}
	injectFault(kv, &faultWAL{truncateErr: syscall.EIO})
	for _, err := range []error{kv.Snapshot(), kv.Delete("key"), kv.Close()} {
		if !errors.Is(err, syscall.EIO) {
			t.Fatalf("missing rotation failure: %v", err)
		}
	}
	kv = openFaultStore(t, opts)
	if !kv.Exists("key") {
		t.Fatal("committed entry lost after failed rotation")
	}
	if err := kv.Snapshot(); err != nil {
		t.Fatal(err)
	}
	if kv.GetStats().WALSize != 0 {
		t.Fatal("WAL not reset")
	}
}

func TestJSONSnapshotChecksHeader(t *testing.T) {
	for _, header := range []string{`{}`, `{"magic":1,"format":"json","version":1}`, `{"magic":1263948628,"format":"json","version":2}`} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "snapshot.json"), []byte(header+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if kv, err := NewKVStore(Options{DataDir: dir}); err == nil {
			_ = kv.Close()
			t.Fatal("invalid snapshot header accepted")
		}
	}
}

func TestJSONRecoveryPreservesRecordBoundary(t *testing.T) {
	opts := Options{DataDir: t.TempDir(), SerializerFormat: FormatJSON}
	kv := openFaultStore(t, opts)
	if err := kv.Set("\xff", nil, 0); err == nil {
		t.Fatal("lossy JSON key accepted")
	}
	if err := kv.Set("first", nil, 0); err != nil {
		t.Fatal(err)
	}
	if err := kv.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(filepath.Join(opts.DataDir, "store.wal"), kv.GetStats().WALSize-1); err != nil {
		t.Fatal(err)
	}
	opts.SerializerFormat = FormatBinary
	kv = openFaultStore(t, opts)
	injectFault(kv, &faultWAL{writeErr: syscall.ENOSPC})
	if err := kv.Set("lost", nil, 0); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("write: %v", err)
	}
	if err := kv.Set("second", nil, 0); err != nil {
		t.Fatal(err)
	}
	if err := kv.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := openFaultStore(t, opts)
	if !reopened.Exists("first") || !reopened.Exists("second") || reopened.Exists("lost") {
		t.Fatal("JSON append changed prior record")
	}
}
