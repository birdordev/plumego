package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/messaging/mq"
)

func newTask(id, topic string) mq.Task {
	now := time.Now()
	return mq.Task{
		ID:        id,
		Topic:     topic,
		Payload:   []byte("payload"),
		CreatedAt: now,
		UpdatedAt: now,
	}
}

// --- Insert ---

func TestMemStore_Insert_OK(t *testing.T) {
	s := NewMemory(DefaultMemConfig())
	task := newTask("t1", "orders")
	if err := s.Insert(t.Context(), task); err != nil {
		t.Fatalf("Insert: %v", err)
	}
}

func TestMemStore_Insert_DuplicateID(t *testing.T) {
	s := NewMemory(DefaultMemConfig())
	task := newTask("t1", "orders")
	_ = s.Insert(t.Context(), task)
	err := s.Insert(t.Context(), task)
	if !errors.Is(err, mq.ErrDuplicateTask) {
		t.Errorf("expected ErrDuplicateTask, got %v", err)
	}
}

func TestMemStore_Insert_DedupeKey(t *testing.T) {
	s := NewMemory(DefaultMemConfig())

	t1 := newTask("t1", "orders")
	t1.DedupeKey = "order-abc"
	_ = s.Insert(t.Context(), t1)

	t2 := newTask("t2", "orders")
	t2.DedupeKey = "order-abc"
	err := s.Insert(t.Context(), t2)
	if !errors.Is(err, mq.ErrDuplicateTask) {
		t.Errorf("expected ErrDuplicateTask for duplicate dedupe key, got %v", err)
	}
}

// --- Reserve ---

func TestMemStore_Reserve_ReturnsQueued(t *testing.T) {
	s := NewMemory(DefaultMemConfig())
	_ = s.Insert(t.Context(), newTask("t1", "orders"))
	_ = s.Insert(t.Context(), newTask("t2", "orders"))

	tasks, err := s.Reserve(t.Context(), mq.ReserveOptions{
		Topics:     []string{"orders"},
		Limit:      10,
		Lease:      30 * time.Second,
		ConsumerID: "worker-1",
		Now:        time.Now(),
	})
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if len(tasks) != 2 {
		t.Errorf("expected 2 tasks, got %d", len(tasks))
	}
}

func TestMemStore_Reserve_ZeroLimit_ReturnsNil(t *testing.T) {
	s := NewMemory(DefaultMemConfig())
	_ = s.Insert(t.Context(), newTask("t1", "orders"))

	tasks, err := s.Reserve(t.Context(), mq.ReserveOptions{Limit: 0})
	if err != nil {
		t.Fatalf("Reserve with limit=0: %v", err)
	}
	if tasks != nil {
		t.Errorf("expected nil, got %v", tasks)
	}
}

func TestMemStore_Reserve_TopicFilter(t *testing.T) {
	s := NewMemory(DefaultMemConfig())
	_ = s.Insert(t.Context(), newTask("t1", "orders"))
	_ = s.Insert(t.Context(), newTask("t2", "payments"))

	tasks, err := s.Reserve(t.Context(), mq.ReserveOptions{
		Topics:     []string{"payments"},
		Limit:      10,
		Lease:      10 * time.Second,
		ConsumerID: "w1",
		Now:        time.Now(),
	})
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if len(tasks) != 1 || tasks[0].Topic != "payments" {
		t.Errorf("expected 1 payments task, got %v", tasks)
	}
}

func TestMemStore_Reserve_ExpiresTask(t *testing.T) {
	s := NewMemory(DefaultMemConfig())
	task := newTask("t1", "orders")
	task.ExpiresAt = time.Now().Add(-time.Hour) // already expired
	_ = s.Insert(t.Context(), task)

	tasks, err := s.Reserve(t.Context(), mq.ReserveOptions{
		Topics:     []string{"orders"},
		Limit:      10,
		ConsumerID: "w1",
		Now:        time.Now(),
	})
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if len(tasks) != 0 {
		t.Errorf("expected 0 tasks (expired), got %d", len(tasks))
	}
}

// --- Ack ---

func TestMemStore_Ack_OK(t *testing.T) {
	s := NewMemory(DefaultMemConfig())
	_ = s.Insert(t.Context(), newTask("t1", "orders"))
	now := time.Now()

	tasks, _ := s.Reserve(t.Context(), mq.ReserveOptions{
		Topics:     []string{"orders"},
		Limit:      1,
		Lease:      time.Minute,
		ConsumerID: "w1",
		Now:        now,
	})

	if err := s.Ack(t.Context(), tasks[0].ID, "w1", now); err != nil {
		t.Fatalf("Ack: %v", err)
	}

	stats, _ := s.Stats(t.Context())
	if stats.Queued != 0 {
		t.Errorf("expected 0 queued after ack, got %d", stats.Queued)
	}
}

func TestMemStore_Ack_NotFound(t *testing.T) {
	s := NewMemory(DefaultMemConfig())
	err := s.Ack(t.Context(), "nonexistent", "w1", time.Now())
	if !errors.Is(err, mq.ErrTaskNotFound) {
		t.Errorf("expected ErrTaskNotFound, got %v", err)
	}
}

func TestMemStore_Ack_WrongConsumer(t *testing.T) {
	s := NewMemory(DefaultMemConfig())
	_ = s.Insert(t.Context(), newTask("t1", "orders"))
	now := time.Now()
	_, _ = s.Reserve(t.Context(), mq.ReserveOptions{
		Topics: []string{"orders"}, Limit: 1, Lease: time.Minute, ConsumerID: "w1", Now: now,
	})

	err := s.Ack(t.Context(), "t1", "wrong-consumer", now)
	if !errors.Is(err, mq.ErrLeaseLost) {
		t.Errorf("expected ErrLeaseLost, got %v", err)
	}
}

// --- Release ---

func TestMemStore_Release_OK(t *testing.T) {
	s := NewMemory(DefaultMemConfig())
	_ = s.Insert(t.Context(), newTask("t1", "orders"))
	now := time.Now()
	_, _ = s.Reserve(t.Context(), mq.ReserveOptions{
		Topics: []string{"orders"}, Limit: 1, Lease: time.Minute, ConsumerID: "w1", Now: now,
	})

	if err := s.Release(t.Context(), "t1", "w1", mq.ReleaseOptions{Now: now}); err != nil {
		t.Fatalf("Release: %v", err)
	}

	stats, _ := s.Stats(t.Context())
	if stats.Queued != 1 {
		t.Errorf("expected task back in queued, got queued=%d", stats.Queued)
	}
}

func TestMemStore_Release_NotFound(t *testing.T) {
	s := NewMemory(DefaultMemConfig())
	err := s.Release(t.Context(), "nope", "w1", mq.ReleaseOptions{})
	if !errors.Is(err, mq.ErrTaskNotFound) {
		t.Errorf("expected ErrTaskNotFound, got %v", err)
	}
}

// --- MoveToDLQ ---

func TestMemStore_MoveToDLQ_OK(t *testing.T) {
	s := NewMemory(DefaultMemConfig())
	_ = s.Insert(t.Context(), newTask("t1", "orders"))
	now := time.Now()
	_, _ = s.Reserve(t.Context(), mq.ReserveOptions{
		Topics: []string{"orders"}, Limit: 1, Lease: time.Minute, ConsumerID: "w1", Now: now,
	})

	if err := s.MoveToDLQ(t.Context(), "t1", "w1", "too many failures", now); err != nil {
		t.Fatalf("MoveToDLQ: %v", err)
	}

	stats, _ := s.Stats(t.Context())
	if stats.Dead != 1 {
		t.Errorf("expected 1 dead, got %d", stats.Dead)
	}
}

func TestMemStore_MoveToDLQ_NotFound(t *testing.T) {
	s := NewMemory(DefaultMemConfig())
	err := s.MoveToDLQ(t.Context(), "nope", "w1", "reason", time.Now())
	if !errors.Is(err, mq.ErrTaskNotFound) {
		t.Errorf("expected ErrTaskNotFound, got %v", err)
	}
}

// --- ExtendLease ---

func TestMemStore_ExtendLease_OK(t *testing.T) {
	s := NewMemory(DefaultMemConfig())
	_ = s.Insert(t.Context(), newTask("t1", "orders"))
	now := time.Now()
	_, _ = s.Reserve(t.Context(), mq.ReserveOptions{
		Topics: []string{"orders"}, Limit: 1, Lease: time.Minute, ConsumerID: "w1", Now: now,
	})

	if err := s.ExtendLease(t.Context(), "t1", "w1", 2*time.Minute, now); err != nil {
		t.Fatalf("ExtendLease: %v", err)
	}
}

func TestMemStore_ExtendLease_NotFound(t *testing.T) {
	s := NewMemory(DefaultMemConfig())
	err := s.ExtendLease(t.Context(), "nope", "w1", time.Minute, time.Now())
	if !errors.Is(err, mq.ErrTaskNotFound) {
		t.Errorf("expected ErrTaskNotFound, got %v", err)
	}
}

// --- Stats ---

func TestMemStore_Stats_AllStatuses(t *testing.T) {
	s := NewMemory(DefaultMemConfig())
	now := time.Now()

	// Insert one per topic to keep topics isolated.

	// Leased: insert into "leased-topic", reserve it.
	_ = s.Insert(t.Context(), newTask("leased", "leased-topic"))
	_, _ = s.Reserve(t.Context(), mq.ReserveOptions{Topics: []string{"leased-topic"}, Limit: 1, Lease: time.Minute, ConsumerID: "w1", Now: now})

	// Dead: insert into "dead-topic", reserve, then move to DLQ.
	_ = s.Insert(t.Context(), newTask("dead", "dead-topic"))
	_, _ = s.Reserve(t.Context(), mq.ReserveOptions{Topics: []string{"dead-topic"}, Limit: 1, Lease: time.Minute, ConsumerID: "w2", Now: now})
	_ = s.MoveToDLQ(t.Context(), "dead", "w2", "fail", now)

	// Queued: just insert into "queued-topic", do not reserve.
	_ = s.Insert(t.Context(), newTask("queued", "queued-topic"))

	stats, err := s.Stats(t.Context())
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if stats.Queued != 1 {
		t.Errorf("Queued = %d, want 1", stats.Queued)
	}
	if stats.Leased != 1 {
		t.Errorf("Leased = %d, want 1", stats.Leased)
	}
	if stats.Dead != 1 {
		t.Errorf("Dead = %d, want 1", stats.Dead)
	}
}

// --- ReplayDLQ ---

func TestMemStore_ReplayDLQ_MovesDeadToQueued(t *testing.T) {
	s := NewMemory(DefaultMemConfig())
	now := time.Now()

	_ = s.Insert(t.Context(), newTask("d1", "orders"))
	_, _ = s.Reserve(t.Context(), mq.ReserveOptions{Topics: []string{"orders"}, Limit: 1, Lease: time.Minute, ConsumerID: "w1", Now: now})
	_ = s.MoveToDLQ(t.Context(), "d1", "w1", "fail", now)

	result, err := s.ReplayDLQ(t.Context(), ReplayOptions{Max: 10})
	if err != nil {
		t.Fatalf("ReplayDLQ: %v", err)
	}
	if result.Replayed != 1 {
		t.Errorf("Replayed = %d, want 1", result.Replayed)
	}

	stats, _ := s.Stats(t.Context())
	if stats.Dead != 0 {
		t.Errorf("expected 0 dead after replay, got %d", stats.Dead)
	}
	if stats.Queued != 1 {
		t.Errorf("expected 1 queued after replay, got %d", stats.Queued)
	}
}

func TestMemStore_ReplayDLQ_NilStore_Error(t *testing.T) {
	var s *MemStore
	_, err := s.ReplayDLQ(context.Background(), ReplayOptions{})
	if err == nil {
		t.Error("expected error for nil MemStore")
	}
}

func TestMemStoreOwnsTaskPayloadAndMeta(t *testing.T) {
	ctx := t.Context()
	s := NewMemory(MemConfig{})
	task := mq.Task{ID: "one", Payload: []byte("original"), Meta: map[string]string{"key": "original"}}
	if err := s.Insert(ctx, task); err != nil {
		t.Fatal(err)
	}
	task.Payload[0] = 'x'
	task.Meta["key"] = "changed"
	now := time.Unix(100, 0)
	got, err := s.Reserve(ctx, mq.ReserveOptions{ConsumerID: "one", Now: now, Lease: time.Second, Limit: 1})
	if err != nil || len(got) != 1 {
		t.Fatalf("Reserve: %v %v", got, err)
	}
	if string(got[0].Payload) != "original" || got[0].Meta["key"] != "original" {
		t.Error("inserted task alias")
	}
	got[0].Payload[0] = 'y'
	got[0].Meta["key"] = "again"
	got, err = s.Reserve(ctx, mq.ReserveOptions{ConsumerID: "two", Now: now.Add(2 * time.Second), Limit: 1})
	if err != nil || len(got) != 1 {
		t.Fatalf("Reserve again: %v %v", got, err)
	}
	if string(got[0].Payload) != "original" || got[0].Meta["key"] != "original" {
		t.Error("reserved task alias")
	}
	if got[0].LeaseOwner != "two" || got[0].Attempts != 2 {
		t.Errorf("unexpected second lease: %+v", got[0])
	}
	if stats, err := s.Stats(ctx); err != nil || stats.Leased != 1 || stats.Queued != 0 {
		t.Errorf("lease stats = %+v, %v", stats, err)
	}
}

func TestMemStoreExtendLeaseDefaults(t *testing.T) {
	for _, tc := range []struct {
		name            string
		lease, duration time.Duration
	}{
		{"zero", 0, mq.DefaultLeaseDuration},
		{"negative", -time.Second, mq.DefaultLeaseDuration},
		{"explicit", time.Minute, time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s := NewMemory(MemConfig{})
			now := time.Unix(100, 0)
			if err := s.Insert(ctx, mq.Task{ID: "one"}); err != nil {
				t.Fatal(err)
			}
			got, err := s.Reserve(ctx, mq.ReserveOptions{ConsumerID: "owner", Now: now, Lease: time.Second, Limit: 1})
			if err != nil || len(got) != 1 {
				t.Fatalf("Reserve = %v, %v", got, err)
			}
			renewed := now.Add(time.Millisecond)
			if err := s.ExtendLease(ctx, "one", "owner", tc.lease, renewed); err != nil {
				t.Fatal(err)
			}
			at := renewed.Add(tc.duration)
			if err := s.ExtendLease(ctx, "one", "other", time.Hour, renewed); !errors.Is(err, mq.ErrLeaseLost) {
				t.Fatalf("wrong owner renewal = %v", err)
			}
			if err := s.Ack(ctx, "one", "owner", at.Add(time.Nanosecond)); !errors.Is(err, mq.ErrLeaseLost) {
				t.Errorf("lease should have expired after %v, got %v", tc.duration, err)
			}
			if err := s.Ack(ctx, "one", "owner", at.Add(-time.Nanosecond)); err != nil {
				t.Errorf("ack immediately before lease boundary: %v", err)
			}
		})
	}
}

func TestLeaseWritesUseStoreClock(t *testing.T) {
	now := time.Unix(1700000000, 0)
	s := NewMemory(MemConfig{Now: func() time.Time { return now }})
	ctx := t.Context()
	if err := s.Insert(ctx, newTask("id", "orders")); err != nil {
		t.Fatal(err)
	}
	claim := func() mq.Task {
		t.Helper()
		tasks, err := s.Reserve(ctx, mq.ReserveOptions{ConsumerID: "worker", Limit: 1, Lease: time.Minute})
		if err != nil || len(tasks) != 1 {
			t.Fatalf("领取任务失败 %v %v", tasks, err)
		}
		return tasks[0]
	}
	task := claim()
	owner := task.LeaseOwner
	now = task.LeaseUntil.Add(time.Nanosecond)
	for _, err := range []error{
		s.Ack(ctx, task.ID, owner, time.Time{}),
		s.Release(ctx, task.ID, owner, mq.ReleaseOptions{}),
		s.MoveToDLQ(ctx, task.ID, owner, "failed", time.Time{}),
		s.ExtendLease(ctx, task.ID, owner, time.Minute, time.Time{}),
	} {
		if !errors.Is(err, mq.ErrLeaseLost) {
			t.Fatalf("未拒绝过期租约 %v", err)
		}
	}
	next := claim()
	now = now.Add(time.Second)
	if err := s.ExtendLease(ctx, next.ID, next.LeaseOwner, time.Minute, time.Time{}); err != nil {
		t.Fatal(err)
	}
	now = next.LeaseUntil.Add(time.Millisecond)
	if err := s.Release(ctx, next.ID, next.LeaseOwner, mq.ReleaseOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := claim().AvailableAt; !got.Equal(now) {
		t.Fatalf("重试时间 %v，预期 %v", got, now)
	}
}

func TestAcceptanceTenantDedupeIndex(t *testing.T) {
	s := NewMemory(DefaultMemConfig())
	for _, task := range []mq.Task{
		{ID: "a", TenantID: "a:b", DedupeKey: "c"},
		{ID: "b", TenantID: "a", DedupeKey: "b:c"},
		{ID: "c", DedupeKey: "a:b:c"},
	} {
		if err := s.Insert(t.Context(), task); err != nil {
			t.Errorf("distinct tenant/key rejected: %v", err)
		}
		task.ID += "-again"
		if err := s.Insert(t.Context(), task); !errors.Is(err, mq.ErrDuplicateTask) {
			t.Errorf("duplicate accepted: %v", err)
		}
	}
}
