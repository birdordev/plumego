package scheduler

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/birdordev/plumego/log"
)

type faultStore struct {
	*MemoryStore
	failure error
	writes  int
}

func (f *faultStore) Save(j StoredJob) error {
	f.writes++
	if f.failure != nil {
		return f.failure
	}
	return f.MemoryStore.Save(j)
}

func TestRequiredStoreAdmission(t *testing.T) {
	task := func(context.Context) error { return nil }
	for _, store := range []Store{nil, NewKVStore(nil, ""), (*MemoryStore)(nil)} {
		s := New(WithRequiredStore(store), WithLogger(nil))
		if id, err := s.Delay("test", time.Hour, task, WithTaskName("work")); id != "" || !errors.Is(err, ErrStoreUnavailable) {
			t.Fatalf("missing backend: id=%s err=%v", id, err)
		}
		if _, ok := s.Status("test"); ok {
			t.Fatal("job was admitted")
		}
	}
	s := New(WithRequiredStore(NewMemoryStore()), WithLogger(nil))
	if _, err := s.Delay("unnamed", time.Hour, task); !errors.Is(err, ErrTaskNameEmpty) {
		t.Fatal(err)
	}
}

func TestSaveFailurePreservesPredecessor(t *testing.T) {
	store := &faultStore{MemoryStore: NewMemoryStore()}
	s := New(WithRequiredStore(store), WithLogger(nil))
	task := func(context.Context) error { return nil }
	if _, err := s.Delay("id", time.Hour, task, WithTaskName("original")); err != nil {
		t.Fatal(err)
	}
	original := s.jobs["id"]
	store.failure = errors.New("storage failure")
	for _, id := range []JobID{"new", "id"} {
		if got, err := s.Delay(id, 0, task, WithTaskName("replacement"), ReplaceExisting()); got != "" || !errors.Is(err, store.failure) {
			t.Fatalf("id=%q err=%v", got, err)
		}
	}
	records, err := store.List()
	if err != nil || len(records) != 1 || records[0].TaskName != "original" || s.jobs["id"] != original || original.canceled.Load() || len(s.jobs) != 1 {
		t.Fatal("failed write changed existing jobs")
	}
}

func TestRecoveryDoesNotOverwriteLiveJobOrResave(t *testing.T) {
	task := func(context.Context) error { return nil }
	store := &faultStore{MemoryStore: NewMemoryStore()}
	if err := store.Save(StoredJob{ID: "restore", RunAt: time.Now().Add(time.Hour), TaskName: "work"}); err != nil {
		t.Fatal(err)
	}
	s := New(WithRequiredStore(store))
	if err := s.RegisterTask("work", task); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Delay("live", time.Hour, task, WithTaskName("work")); err != nil {
		t.Fatal(err)
	}
	live := s.jobs["live"]
	store.failure = errors.New("read only")
	s.Start()
	if err := s.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s.jobs["restore"] == nil || s.jobs["live"] != live || store.writes != 2 {
		t.Fatalf("recovery changed live state or rewrote storage: %d writes", store.writes)
	}
}

func TestBatchCancellationReportsDeletionFailures(t *testing.T) {
	var output bytes.Buffer
	logger := log.NewLogger(log.LoggerConfig{Format: log.LoggerFormatJSON, Output: &output, ErrorOutput: &output})
	store := &terminalDeleteStore{MemoryStore: NewMemoryStore(), failures: 2}
	s := New(WithStore(store), WithLogger(logger))
	if _, err := s.Delay("terminal", time.Hour, func(context.Context) error { return nil }, WithTaskName("work"), WithGroup("team")); err != nil {
		t.Fatal(err)
	}
	if s.CancelByGroup("team") != 1 || store.calls != 2 || !strings.Contains(output.String(), "scheduler terminal job cleanup failed") {
		t.Fatalf("delete attempts=%d log=%s", store.calls, output.String())
	}
	if !s.Cancel("terminal") {
		t.Fatal("retry failed")
	}
	if jobs, err := store.List(); err != nil || len(jobs) != 0 {
		t.Fatalf("retry left %d jobs: %v", len(jobs), err)
	}
}
