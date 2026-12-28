package store

import (
	"container/heap"
	"context"
	"maps"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/birdordev/plumego/x/messaging/mq"
)

type MemStore struct {
	mu         sync.RWMutex
	tasks      map[string]*memRecord
	retired    map[string]struct{}
	expired    int64
	dead       int64
	queued     map[string]*taskDeadlines
	spareQueue *taskDeadlines
	leased     taskDeadlines
	expires    taskDeadlines
	dedupe     map[dedupeKey]struct{}
	nowFunc    func() time.Time
}

type memRecord struct {
	task        mq.Task
	status      string
	lastError   string
	lastErrorAt time.Time
}

func NewMemory(cfg MemConfig) *MemStore {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &MemStore{
		tasks:   make(map[string]*memRecord),
		retired: make(map[string]struct{}),
		queued:  make(map[string]*taskDeadlines),
		leased:  taskDeadlines{kind: leaseDeadline},
		expires: taskDeadlines{kind: expiryDeadline},
		dedupe:  make(map[dedupeKey]struct{}),
		nowFunc: cfg.Now,
	}
}

var _ mq.TaskStore = (*MemStore)(nil)

// Only replayable tasks need their payload, metadata and failure history.
// Keep IDs and tenant dedupe keys for the lifetime of the store.
func (m *MemStore) retire(rec *memRecord) {
	delete(m.tasks, rec.task.ID)
	m.retired[rec.task.ID] = struct{}{}
}

// lock checks again after contention, before any queue mutation.
func (m *MemStore) lock(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return err
	}
	return nil
}

// Insert stores a task with its own payload and metadata.
func (m *MemStore) Insert(ctx context.Context, task mq.Task) error {
	if err := m.lock(ctx); err != nil {
		return err
	}
	defer m.mu.Unlock()

	if _, exists := m.tasks[task.ID]; exists {
		return mq.ErrDuplicateTask
	}
	if _, exists := m.retired[task.ID]; exists {
		return mq.ErrDuplicateTask
	}
	if task.DedupeKey != "" {
		key := dedupeKey{task.TenantID, task.DedupeKey}
		if _, exists := m.dedupe[key]; exists {
			return mq.ErrDuplicateTask
		}
		m.dedupe[key] = struct{}{}
	}

	rec := &memRecord{task: cloneTask(task), status: mq.TaskStatusQueued}
	m.tasks[task.ID] = rec
	m.queueRecord(rec)
	return nil
}

// Reserve returns leased tasks with caller-owned payloads and metadata.
func (m *MemStore) Reserve(ctx context.Context, opts mq.ReserveOptions) ([]mq.Task, error) {
	if err := m.lock(ctx); err != nil {
		return nil, err
	}
	defer m.mu.Unlock()

	if opts.Limit <= 0 {
		return nil, nil
	}
	if opts.Now.IsZero() {
		opts.Now = m.nowFunc()
	}
	if opts.Lease <= 0 {
		opts.Lease = mq.DefaultLeaseDuration
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var candidates reserveCandidates
	bounded := opts.Limit <= 64
	for m.expires.Len() != 0 && !m.expires.deadline(m.expires.entries[0]).After(opts.Now) {
		rec := m.expires.entries[0]
		m.unqueueRecord(rec)
		m.retire(rec)
		m.expired++
	}

	consider := func(rec *memRecord) {
		if !bounded {
			candidates = append(candidates, rec)
		} else if len(candidates) < opts.Limit {
			heap.Push(&candidates, rec)
		} else if compareReserveCandidates(rec, candidates[0]) < 0 {
			candidates[0] = rec
			if opts.Limit > 1 {
				heap.Fix(&candidates, 0)
			}
		}
	}
	m.visitQueued(opts, consider)
	m.visitExpiredLeases(opts, consider)
	slices.SortFunc(candidates, compareReserveCandidates)

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	limit := opts.Limit
	if limit > len(candidates) {
		limit = len(candidates)
	}

	selected := make([]mq.Task, 0, limit)
	for i := 0; i < limit; i++ {
		rec := candidates[i]
		if rec.status == mq.TaskStatusQueued {
			m.unqueueRecord(rec)
			m.leased.push(rec)
		}
		rec.status = mq.TaskStatusLeased
		rec.task.LeaseOwner = opts.ConsumerID
		rec.task.LeaseUntil = opts.Now.Add(opts.Lease)
		m.leased.fix(rec)
		rec.task.Attempts++
		rec.task.UpdatedAt = opts.Now
		selected = append(selected, cloneTask(rec.task))
	}

	return selected, nil
}

func (m *MemStore) visitExpiredLeases(opts mq.ReserveOptions, consider func(*memRecord)) {
	var expiredLeases []*memRecord
	m.leased.visit(0, opts.Now, func(rec *memRecord) {
		if rec.task.LeaseUntil.IsZero() || rec.task.LeaseUntil.After(opts.Now) {
			return
		}
		if !rec.task.ExpiresAt.IsZero() && !rec.task.ExpiresAt.After(opts.Now) {
			expiredLeases = append(expiredLeases, rec)
			return
		}
		if !rec.task.AvailableAt.After(opts.Now) && (len(opts.Topics) == 0 || topicAllowed(rec.task.Topic, opts.Topics)) {
			consider(rec)
		}
	})
	for _, rec := range expiredLeases {
		m.leased.remove(rec)
		m.retire(rec)
		m.expired++
	}
}

func (m *MemStore) visitQueued(opts mq.ReserveOptions, consider func(*memRecord)) {
	if len(opts.Topics) == 0 {
		for _, queue := range m.queued {
			queue.visit(0, opts.Now, consider)
		}
	} else {
		for i, topic := range opts.Topics {
			if slices.Contains(opts.Topics[:i], topic) {
				continue
			}
			if queue := m.queued[topic]; queue != nil {
				queue.visit(0, opts.Now, consider)
			}
		}
	}
}

func compareReserveCandidates(a, b *memRecord) int {
	if a.task.Priority > b.task.Priority {
		return -1
	}
	if a.task.Priority < b.task.Priority {
		return 1
	}
	return a.task.CreatedAt.Compare(b.task.CreatedAt)
}

type reserveCandidates []*memRecord

func (c reserveCandidates) Len() int           { return len(c) }
func (c reserveCandidates) Less(i, j int) bool { return compareReserveCandidates(c[i], c[j]) > 0 }
func (c reserveCandidates) Swap(i, j int)      { c[i], c[j] = c[j], c[i] }
func (c *reserveCandidates) Push(value any)    { *c = append(*c, value.(*memRecord)) }
func (c *reserveCandidates) Pop() any {
	last := len(*c) - 1
	value := (*c)[last]
	(*c)[last] = nil
	*c = (*c)[:last]
	return value
}

func cloneTask(task mq.Task) mq.Task {
	task.Payload = slices.Clone(task.Payload)
	task.Meta = maps.Clone(task.Meta)
	return task
}

func (m *MemStore) leasedTask(ctx context.Context, id, owner string, now time.Time) (*memRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rec, ok := m.tasks[id]
	if !ok {
		if _, exists := m.retired[id]; exists {
			return nil, mq.ErrLeaseLost
		}
		return nil, mq.ErrTaskNotFound
	}
	if rec.status != mq.TaskStatusLeased || rec.task.LeaseOwner != owner || !rec.task.LeaseUntil.After(now) {
		return nil, mq.ErrLeaseLost
	}
	return rec, nil
}

func (m *MemStore) Ack(ctx context.Context, taskID, consumerID string, now time.Time) error {
	if err := m.lock(ctx); err != nil {
		return err
	}
	defer m.mu.Unlock()

	if now.IsZero() {
		now = m.nowFunc()
	}
	rec, err := m.leasedTask(ctx, taskID, consumerID, now)
	if err != nil {
		return err
	}

	m.leased.remove(rec)
	m.retire(rec)
	return nil
}

func (m *MemStore) Release(ctx context.Context, taskID, consumerID string, opts mq.ReleaseOptions) error {
	if err := m.lock(ctx); err != nil {
		return err
	}
	defer m.mu.Unlock()

	if opts.Now.IsZero() {
		opts.Now = m.nowFunc()
	}
	if opts.RetryAt.IsZero() {
		opts.RetryAt = opts.Now
	}
	rec, err := m.leasedTask(ctx, taskID, consumerID, opts.Now)
	if err != nil {
		return err
	}

	m.leased.remove(rec)
	rec.status = mq.TaskStatusQueued
	rec.task.LeaseOwner = ""
	rec.task.LeaseUntil = time.Time{}
	rec.task.AvailableAt = opts.RetryAt
	m.queueRecord(rec)
	rec.task.UpdatedAt = opts.Now
	rec.lastError = opts.Reason
	rec.lastErrorAt = opts.Now
	return nil
}

func (m *MemStore) MoveToDLQ(ctx context.Context, taskID, consumerID, reason string, now time.Time) error {
	if err := m.lock(ctx); err != nil {
		return err
	}
	defer m.mu.Unlock()

	if now.IsZero() {
		now = m.nowFunc()
	}
	rec, err := m.leasedTask(ctx, taskID, consumerID, now)
	if err != nil {
		return err
	}

	rec.status = mq.TaskStatusDead
	m.dead++
	m.leased.remove(rec)
	rec.task.LeaseOwner = ""
	rec.task.LeaseUntil = time.Time{}
	rec.task.UpdatedAt = now
	rec.lastError = reason
	rec.lastErrorAt = now
	return nil
}

func (m *MemStore) ExtendLease(ctx context.Context, taskID, consumerID string, lease time.Duration, now time.Time) error {
	if err := m.lock(ctx); err != nil {
		return err
	}
	defer m.mu.Unlock()

	if now.IsZero() {
		now = m.nowFunc()
	}
	rec, err := m.leasedTask(ctx, taskID, consumerID, now)
	if err != nil {
		return err
	}

	if lease <= 0 {
		lease = mq.DefaultLeaseDuration
	}
	rec.task.LeaseUntil = now.Add(lease)
	m.leased.fix(rec)
	rec.task.UpdatedAt = now
	return nil
}

func (m *MemStore) Stats(ctx context.Context) (mq.Stats, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if err := ctx.Err(); err != nil {
		return mq.Stats{}, err
	}
	leased := int64(m.leased.Len())
	return mq.Stats{Queued: int64(len(m.tasks)) - leased - m.dead, Leased: leased, Dead: m.dead, Expired: m.expired}, nil
}

// ReplayDLQ moves tasks from the dead-letter state back to queued.
func (m *MemStore) ReplayDLQ(ctx context.Context, opts ReplayOptions) (ReplayResult, error) {
	if m == nil {
		return ReplayResult{}, mq.ErrNotInitialized
	}

	now := opts.Now
	if now.IsZero() {
		now = m.nowFunc()
	}
	availableAt := opts.AvailableAt
	if availableAt.IsZero() {
		availableAt = now
	}

	if err := m.lock(ctx); err != nil {
		return ReplayResult{}, err
	}
	defer m.mu.Unlock()

	dead := make([]*memRecord, 0, m.dead)
	for _, rec := range m.tasks {
		if rec.status == mq.TaskStatusDead {
			dead = append(dead, rec)
		}
	}

	if len(dead) == 0 {
		return ReplayResult{Replayed: 0, Remaining: 0}, nil
	}

	sort.Slice(dead, func(i, j int) bool {
		return dead[i].task.UpdatedAt.Before(dead[j].task.UpdatedAt)
	})

	if err := ctx.Err(); err != nil {
		return ReplayResult{}, err
	}
	limit := opts.Max
	if limit <= 0 || limit > len(dead) {
		limit = len(dead)
	}

	for i := 0; i < limit; i++ {
		rec := dead[i]
		rec.status = mq.TaskStatusQueued
		rec.task.LeaseOwner = ""
		rec.task.LeaseUntil = time.Time{}
		rec.task.AvailableAt = availableAt
		m.queueRecord(rec)
		rec.task.UpdatedAt = now
		if opts.ResetAttempts {
			rec.task.Attempts = 0
		}
	}

	m.dead -= int64(limit)
	return ReplayResult{
		Replayed:  limit,
		Remaining: len(dead) - limit,
	}, nil
}

type dedupeKey struct {
	tenant, key string
}

func topicAllowed(topic string, topics []string) bool {
	for _, t := range topics {
		if t == topic {
			return true
		}
	}
	return false
}
