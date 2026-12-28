package mq

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type TaskHandler func(ctx context.Context, task Task) error

type WorkerConfig struct {
	ConsumerID    string
	Pool          string
	Version       string
	Concurrency   int
	LeaseDuration time.Duration
	PollInterval  time.Duration
	// MaxIdlePollInterval caps exponential backoff. Zero keeps polling fixed.
	MaxIdlePollInterval time.Duration
	// Wake delivers queue hints. Give each worker a separate subscription.
	Wake                <-chan struct{}
	MaxInflight         int
	RetryPolicy         RetryPolicy
	LeaseExtendInterval time.Duration
	// MaxQueueWait starts at AvailableAt. MaxTaskAge starts at CreatedAt.
	MaxQueueWait time.Duration
	MaxTaskAge   time.Duration
	TaskTimeout  time.Duration
	// BeginExecution records the execution attempt before dispatch. Zero
	// exhausts the budget. ErrExecutionHandled means the callback committed
	// the transition. ErrClaimPaused releases the claim. Other errors leave
	// the lease to expire.
	BeginExecution func(context.Context, Task) (int, error)
	// ResolveOutcome returns true for committed effects and false for safe
	// retries. An error leaves the outcome unknown and requests dead-lettering.
	ResolveOutcome func(context.Context, Task) (bool, error)
	// ShutdownTimeout bounds Stop and individual task finalization calls.
	ShutdownTimeout time.Duration
	MetricsObserver MetricsObserver
	Deduper         TaskDeduper
	// DedupeKeyFunc selects a nonblank business key once per claim. The
	// worker scopes it to TenantID before both TaskDeduper operations.
	DedupeKeyFunc   func(Task) string
	DedupeTTL       time.Duration
	DedupeErrorHook func(ctx context.Context, task Task, err error)
	// FinalizationErrorHook reports unresolved writes for the current claim.
	FinalizationErrorHook func(ctx context.Context, taskID, operation string, err error)
}

type Worker struct {
	identity WorkerIdentity
	queue    *TaskQueue
	config   WorkerConfig
	mu       sync.RWMutex
	handlers map[string]TaskHandler

	tasksCh           chan Task
	capacityAvailable chan struct{}
	runCtx            context.Context
	runCancel         context.CancelFunc
	pollCtx           context.Context
	pollCancel        context.CancelFunc
	wg                sync.WaitGroup
	startMu           sync.Mutex
	started           bool
	inflight          atomic.Int64

	inflightMu    sync.Mutex
	inflightTasks map[taskClaim]inflightTask
	pollDone      chan struct{}
	workersDone   chan struct{}
	closeOnce     sync.Once
	cleanup       chan struct{}
}

// WorkerIdentity identifies this instance, pool and version.
type WorkerIdentity struct {
	ConsumerID string
	InstanceID string
	Pool       string
	Version    string
}

func (w *Worker) Identity() WorkerIdentity { return w.identity }

type taskClaim struct {
	id, owner string
}

type inflightTask struct {
	executing bool
}

func NewWorker(q *TaskQueue, cfg WorkerConfig) *Worker {
	if cfg.ConsumerID == "" {
		cfg.ConsumerID = defaultConsumerID()
	}
	return &Worker{
		identity:          WorkerIdentity{ConsumerID: cfg.ConsumerID, InstanceID: rand.Text(), Pool: cfg.Pool, Version: cfg.Version},
		queue:             q,
		config:            cfg,
		handlers:          make(map[string]TaskHandler),
		capacityAvailable: make(chan struct{}, 1),
		cleanup:           make(chan struct{}, 1),
	}
}

func (w *Worker) Register(topic string, handler TaskHandler) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.handlers == nil {
		w.handlers = make(map[string]TaskHandler)
	}
	w.handlers[topic] = handler
}

// Start launches the poller and handlers once and returns immediately.
// Call Stop with a live context even if the parent has already been canceled.
func (w *Worker) Start(ctx context.Context) {
	if w == nil || w.queue == nil {
		return
	}
	w.startMu.Lock()
	defer w.startMu.Unlock()
	if w.started {
		return
	}
	w.started = true
	if ctx == nil {
		ctx = context.Background()
	}

	w.config = normalizeWorkerConfig(w.config)
	w.runCtx, w.runCancel = context.WithCancel(ctx)
	w.pollCtx, w.pollCancel = context.WithCancel(ctx)
	w.tasksCh = make(chan Task, w.config.MaxInflight)
	if w.inflightTasks == nil {
		w.inflightTasks = make(map[taskClaim]inflightTask)
	}
	if w.pollDone == nil {
		w.pollDone = make(chan struct{})
	}

	w.wg.Add(1)
	go w.pollLoop()

	for i := 0; i < w.config.Concurrency; i++ {
		w.wg.Add(1)
		go w.workerLoop()
	}
	w.workersDone = make(chan struct{})
	go func() {
		w.wg.Wait()
		// Parent cancellation can leave prefetched tasks without a receiver.
		// Stop retains their claim IDs for handoff.
		w.closeTasks()
		for range w.tasksCh {
			w.inflight.Add(-1)
		}
		close(w.workersDone)
	}()
}

// Stop drains within the earlier of the caller deadline and ShutdownTimeout.
// After cancellation it hands off only claims without active handlers or resolvers.
func (w *Worker) Stop(ctx context.Context) error {
	if w == nil {
		return nil
	}
	w.startMu.Lock()
	started := w.started
	w.startMu.Unlock()
	if !started {
		return nil
	}

	if ctx == nil {
		ctx = context.Background()
	}
	if w.config.ShutdownTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, w.config.ShutdownTimeout)
		defer cancel()
	}

	drainCtx := ctx
	if deadline, ok := ctx.Deadline(); ok {
		cleanupBudget := min(time.Second, time.Until(deadline)/10)
		if cleanupBudget > 0 {
			var cancel context.CancelFunc
			drainCtx, cancel = context.WithDeadline(ctx, deadline.Add(-cleanupBudget))
			defer cancel()
		}
	}

	if w.pollCancel != nil {
		w.pollCancel()
	}

	if err := waitForWorkerSignal(drainCtx, w.pollDone); err != nil {
		return errors.Join(err, w.forceStop(ctx))
	}

	w.closeTasks()

	if err := waitForWorkerSignal(drainCtx, w.workersDone); err != nil {
		return errors.Join(err, w.forceStop(ctx))
	}
	w.runCancel()
	return w.releaseInflight(ctx)
}

func (w *Worker) pollLoop() {
	defer w.wg.Done()
	defer func() {
		if w.pollDone != nil {
			close(w.pollDone)
		}
	}()

	wake := w.config.Wake
	idle := w.config.PollInterval
	for {
		select {
		case <-w.pollCtx.Done():
			return
		default:
		}

		topics := w.registeredTopics()
		if len(topics) == 0 {
			if !sleepWithContext(w.pollCtx, w.config.PollInterval) {
				return
			}
			continue
		}

		available := w.config.MaxInflight - int(w.inflight.Load())
		if available <= 0 {
			select {
			case <-w.pollCtx.Done():
				return
			case <-w.capacityAvailable:
			}
			continue
		}

		limit := w.config.Concurrency
		if available < limit {
			limit = available
		}

		tasks, err := w.queue.ReserveFenced(w.pollCtx, ReserveOptions{
			Topics:     topics,
			Limit:      limit,
			Lease:      w.config.LeaseDuration,
			ConsumerID: w.identity.ConsumerID + "/" + w.identity.InstanceID,
		})
		if err != nil {
			delay := jitterIdlePoll(idle, w.config.PollInterval, w.config.MaxIdlePollInterval)
			if !sleepWithContext(w.pollCtx, delay) {
				return
			}
			idle = nextIdlePoll(idle, w.config.MaxIdlePollInterval)
			continue
		}
		if len(tasks) == 0 {
			delay := w.idlePollDelay(topics, idle)
			notified, running := w.waitIdle(delay, &wake)
			if !running {
				return
			}
			if notified {
				idle = w.config.PollInterval
			} else {
				idle = nextIdlePoll(idle, w.config.MaxIdlePollInterval)
			}
			continue
		}

		idle = w.config.PollInterval
		w.trackInflight(tasks)
		for i, task := range tasks {
			select {
			case <-w.runCtx.Done():
				// Forced shutdown owns the remaining leases. They were
				// reserved but will never reach a handler.
				w.inflight.Add(-int64(len(tasks) - i))
				return
			case w.tasksCh <- task:
			}
		}
	}
}

func (w *Worker) workerLoop() {
	defer w.wg.Done()

	for {
		select {
		case <-w.runCtx.Done():
			return
		case task, ok := <-w.tasksCh:
			if !ok {
				return
			}
			w.handleTask(task)
		}
	}
}

func (w *Worker) handleTask(task Task) {
	defer func() {
		w.inflight.Add(-1)
		select {
		case w.capacityAvailable <- struct{}{}:
		default:
		}
	}()
	defer func() {
		// Leave shutdown cleanup ownership intact when the operation was
		// canceled by the worker lifecycle.
		if w.runCtx.Err() == nil {
			w.untrackInflight(taskClaim{task.ID, task.LeaseOwner})
		}
	}()

	if w.runCtx.Err() != nil || (!task.LeaseUntil.IsZero() && !time.Now().Before(task.LeaseUntil)) {
		return
	}

	key, proceed := w.checkCompletion(task)
	if !proceed {
		return
	}
	totalDeadline := workerDeadline(task.CreatedAt, w.config.MaxTaskAge)
	queueDeadline := workerDeadline(task.AvailableAt, w.config.MaxQueueWait)
	if w.rejectExpired(task, totalDeadline, queueDeadline) {
		return
	}
	if w.config.BeginExecution == nil && task.MaxAttempts > 0 && task.Attempts > task.MaxAttempts {
		w.deadLetter(task, "max attempts exceeded")
		return
	}

	handler := w.handlerFor(task.Topic)
	if handler == nil {
		if w.config.BeginExecution != nil {
			w.deadLetter(task, "permanent task failure")
			return
		}
		err := fmt.Errorf("no handler registered for topic %s", task.Topic)
		w.failTask(task, err)
		return
	}

	if !w.confirmClaim(&task) || w.rejectExpired(task, totalDeadline, queueDeadline) {
		return
	}
	w.executeClaim(task, handler, totalDeadline, key)
}

// Resolve the key once per claim, before the handler can mutate task metadata.
func (w *Worker) checkCompletion(task Task) (string, bool) {
	if w.config.Deduper == nil {
		return "", true
	}
	key := w.dedupeKey(task)
	if key == "" {
		w.reportDedupeError(w.runCtx, task, ErrInvalidConfig)
		w.deadLetter(task, "invalid task completion key")
		return "", false
	}
	ctx, cancel := w.claimContext(w.runCtx, task)
	completed, err := w.config.Deduper.IsCompleted(ctx, key)
	if err == nil {
		err = ctx.Err()
	}
	cancel()
	if err != nil {
		w.reportDedupeError(w.runCtx, task, err)
		if w.runCtx.Err() == nil && (task.LeaseUntil.IsZero() || time.Now().Before(task.LeaseUntil)) {
			w.failTask(task, err)
		}
		return "", false
	}
	if completed {
		w.ackTask(task, "")
		return "", false
	}
	return key, true
}

func (w *Worker) reportDedupeError(ctx context.Context, task Task, err error) {
	if hook := w.config.DedupeErrorHook; hook != nil {
		hook(ctx, task, err)
	}
}

func (w *Worker) rejectExpired(task Task, totalDeadline, queueDeadline time.Time) bool {
	now := time.Now()
	if !totalDeadline.IsZero() && !now.Before(totalDeadline) {
		w.deadLetter(task, "task age limit exceeded")
		return true
	}
	if !queueDeadline.IsZero() && !now.Before(queueDeadline) {
		w.deadLetter(task, "task queue wait limit exceeded")
		return true
	}
	return false
}

func (w *Worker) executeClaim(task Task, handler TaskHandler, totalDeadline time.Time, key string) {
	deadline := totalDeadline
	if w.config.TaskTimeout > 0 {
		candidate := time.Now().Add(w.config.TaskTimeout)
		if deadline.IsZero() || candidate.Before(deadline) {
			deadline = candidate
		}
	}
	var taskCtx context.Context
	var cancel context.CancelFunc
	if deadline.IsZero() {
		taskCtx, cancel = context.WithCancel(w.runCtx)
	} else {
		taskCtx, cancel = context.WithDeadline(w.runCtx, deadline)
	}
	if w.config.BeginExecution != nil {
		attempt, ok := w.startAttempt(taskCtx, task)
		if !ok {
			cancel()
			return
		}
		if attempt <= 0 {
			cancel()
			w.deadLetter(task, "max attempts exceeded")
			return
		}
		task.ExecutionAttempts = attempt
	}
	var leaseLost atomic.Bool
	leaseDone := make(chan struct{})
	confirmedUntil := task.LeaseUntil

	if w.config.LeaseExtendInterval > 0 {
		go func() {
			defer close(leaseDone)
			confirmedUntil = w.extendLeaseLoop(taskCtx, task, &leaseLost, cancel)
		}()
	} else {
		close(leaseDone)
	}

	err := w.runTaskHandler(taskCtx, task, handler)
	timedOut := errors.Is(taskCtx.Err(), context.DeadlineExceeded)
	cancel()
	<-leaseDone

	task.LeaseUntil = confirmedUntil
	if leaseLost.Load() || w.runCtx.Err() != nil || (!confirmedUntil.IsZero() && !time.Now().Before(confirmedUntil)) {
		return
	}

	if timedOut && !totalDeadline.IsZero() && !time.Now().Before(totalDeadline) {
		w.deadLetter(task, "task age limit exceeded")
		return
	}
	if timedOut && taskFailure(err).Kind == TaskFailureTransient {
		err = context.DeadlineExceeded
	}
	if err == nil {
		w.ackTask(task, key)
		return
	}

	w.failTask(task, err)
}

func (w *Worker) startAttempt(taskCtx context.Context, task Task) (int, bool) {
	startCtx, finish := w.claimContext(taskCtx, task)
	n, err := w.config.BeginExecution(startCtx, task)
	startErr := startCtx.Err()
	finish()
	if errors.Is(err, ErrExecutionHandled) {
		return 0, false
	}
	if errors.Is(err, ErrClaimPaused) && startErr == nil {
		releaseCtx, endRelease := w.claimContext(taskCtx, task)
		w.finalizeTask(releaseCtx, task, "release", func() error {
			return w.queue.Release(releaseCtx, task.ID, task.LeaseOwner, ReleaseOptions{
				RetryAt: task.AvailableAt, Reason: "schedule claim paused", Now: time.Now(),
			})
		})
		endRelease()
		return 0, false
	}
	if err != nil || startErr != nil {
		if hook := w.config.FinalizationErrorHook; hook != nil && !errors.Is(err, ErrLeaseLost) {
			hook(taskCtx, task.ID, "execution_start", errors.Join(err, startErr))
		}
		return 0, false
	}

	return n, true
}

func (w *Worker) runTaskHandler(taskCtx context.Context, task Task, handler TaskHandler) error {
	var err error
	if taskCtx.Err() == nil && w.beginHandler(task) {
		err = callTaskHandler(taskCtx, handler, task)
		if err == nil && errors.Is(taskCtx.Err(), context.DeadlineExceeded) {
			err = &TaskFailure{Kind: TaskFailureOutcomeUnknown}
		}
		if taskFailure(err).Kind == TaskFailureOutcomeUnknown && w.config.ResolveOutcome != nil && taskCtx.Err() == nil {
			done, resolveErr := callOutcomeResolver(taskCtx, w.config.ResolveOutcome, task)
			if resolveErr == nil && taskCtx.Err() == nil {
				if done {
					err = nil
				} else {
					err = &TaskFailure{Kind: TaskFailureTransient, Cause: err}
				}
			}
		}
		w.endHandler(task)
	}
	return err
}

func workerDeadline(origin time.Time, interval time.Duration) time.Time {
	if origin.IsZero() || interval <= 0 {
		return time.Time{}
	}
	return origin.Add(interval)
}

func (w *Worker) confirmClaim(task *Task) bool {
	if w.runCtx.Err() != nil {
		return false
	}
	if task.LeaseUntil.IsZero() {
		return true
	}
	now := time.Now()
	if !now.Before(task.LeaseUntil) {
		return false
	}
	ctx, cancel := context.WithDeadline(w.runCtx, minTime(task.LeaseUntil, now.Add(w.config.LeaseExtendInterval)))
	defer cancel()
	if err := w.queue.ExtendLease(ctx, task.ID, task.LeaseOwner, w.config.LeaseDuration, now); err != nil || ctx.Err() != nil {
		return false
	}
	task.LeaseUntil = now.Add(w.config.LeaseDuration)
	return true
}

func (w *Worker) deadLetter(task Task, reason string) {
	ctx, cancel := w.claimContext(w.runCtx, task)
	defer cancel()
	w.finalizeTask(ctx, task, "dlq", func() error {
		return w.queue.MoveToDLQ(ctx, task.ID, task.LeaseOwner, reason, time.Now())
	})
}

// Before and after handler execution there is no running lease renewal.
// Bound each operation by the last confirmed lease and its own timeout.
func (w *Worker) claimContext(parent context.Context, task Task) (context.Context, context.CancelFunc) {
	deadline := time.Now().Add(w.config.ShutdownTimeout)
	if !task.LeaseUntil.IsZero() {
		deadline = minTime(deadline, task.LeaseUntil)
	}
	return context.WithDeadline(parent, deadline)
}

func (w *Worker) ackTask(task Task, key string) {
	ctx, cancel := w.claimContext(w.runCtx, task)
	defer cancel()
	if ctx.Err() != nil {
		return
	}
	if key != "" {
		err := w.config.Deduper.MarkCompleted(ctx, key, w.config.DedupeTTL)
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			w.reportDedupeError(ctx, task, err)
			// The handler already succeeded. Reconcile the receipt before replay.
			if w.runCtx.Err() == nil && (task.LeaseUntil.IsZero() || time.Now().Before(task.LeaseUntil)) {
				w.deadLetter(task, "task completion unconfirmed")
			}
			return
		}
	}
	w.finalizeTask(ctx, task, "ack", func() error {
		return w.queue.Ack(ctx, task.ID, task.LeaseOwner, time.Now())
	})
}

func (w *Worker) failTask(task Task, err error) {
	failure := taskFailure(err)
	switch failure.Kind {
	case TaskFailurePermanent:
		w.deadLetter(task, "permanent task failure")
		return
	case TaskFailureOutcomeUnknown:
		w.deadLetter(task, "task outcome unknown")
		return
	}
	maxAttempts := task.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = DefaultTaskMaxAttempts
	}
	attempt := task
	if task.ExecutionAttempts > 0 {
		attempt.Attempts = task.ExecutionAttempts
	}
	if attempt.Attempts >= maxAttempts {
		w.deadLetter(task, "task failed")
		return
	}

	delay := w.config.RetryPolicy.NextDelay(attempt, err)
	reason := "task failed"
	if failure.Kind == TaskFailureRateLimited {
		delay = max(delay, failure.RetryAfter)
		reason = "task rate limited"
	} else if errors.Is(err, context.DeadlineExceeded) {
		reason = "task execution timed out"
	}
	retryAt := time.Now().Add(max(delay, 0))
	if deadline := workerDeadline(task.CreatedAt, w.config.MaxTaskAge); !deadline.IsZero() && !retryAt.Before(deadline) {
		w.deadLetter(task, "task retry would exceed age limit")
		return
	}
	ctx, cancel := w.claimContext(w.runCtx, task)
	defer cancel()
	w.finalizeTask(ctx, task, "release", func() error {
		return w.queue.Release(ctx, task.ID, task.LeaseOwner, ReleaseOptions{
			RetryAt: retryAt,
			Reason:  reason,
			Now:     time.Now(),
		})
	})
}

func (w *Worker) finalizeTask(ctx context.Context, task Task, operation string, write func() error) {
	if ctx.Err() != nil {
		return
	}
	if err := write(); err != nil {
		if ctx.Err() == nil && !errors.Is(err, ErrLeaseLost) && !errors.Is(err, ErrTaskNotFound) {
			if retryErr := write(); retryErr == nil {
				w.observeLatency(task)
				return
			} else {
				err = errors.Join(err, retryErr)
			}
		}
		if hook := w.config.FinalizationErrorHook; hook != nil {
			hook(ctx, task.ID, operation, err)
		}
		return
	}
	w.observeLatency(task)
}

func callTaskHandler(ctx context.Context, handler TaskHandler, task Task) (err error) {
	defer func() {
		if recover() != nil {
			err = errTaskHandlerPanic
		}
	}()
	return handler(ctx, task)
}

func callOutcomeResolver(ctx context.Context, resolver func(context.Context, Task) (bool, error), task Task) (done bool, err error) {
	defer func() {
		if recover() != nil {
			err = errTaskHandlerPanic
		}
	}()
	return resolver(ctx, task)
}

var errTaskHandlerPanic = errors.New("task handler panicked")

func (w *Worker) extendLeaseLoop(ctx context.Context, task Task, leaseLost *atomic.Bool, cancel context.CancelFunc) time.Time {
	expiry := task.LeaseUntil
	if expiry.IsZero() {
		expiry = time.Now().Add(w.config.LeaseDuration)
	}
	// A blocked renewal must not extend execution past the last confirmed lease.
	watchdog := time.AfterFunc(time.Until(expiry), func() {
		leaseLost.Store(true)
		cancel()
	})
	defer watchdog.Stop()
	timer := time.NewTimer(min(w.config.LeaseExtendInterval, time.Until(expiry)))
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return expiry
		case <-timer.C:
		}
		now := time.Now()
		if !now.Before(expiry) {
			break
		}
		renewCtx, stopRenew := context.WithDeadline(ctx, minTime(expiry, now.Add(w.config.LeaseExtendInterval)))
		err := w.queue.ExtendLease(renewCtx, task.ID, task.LeaseOwner, w.config.LeaseDuration, now)
		renewErr := renewCtx.Err()
		stopRenew()
		if errors.Is(err, ErrLeaseLost) || errors.Is(err, ErrTaskNotFound) || !time.Now().Before(expiry) {
			break
		}
		if err == nil && renewErr == nil {
			if !watchdog.Stop() || !time.Now().Before(expiry) {
				break
			}
			expiry = now.Add(w.config.LeaseDuration)
			watchdog.Reset(time.Until(expiry))
		}
		timer.Reset(min(w.config.LeaseExtendInterval, time.Until(expiry)))
	}
	leaseLost.Store(true)
	cancel()
	return expiry
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func (w *Worker) registeredTopics() []string {
	w.mu.RLock()
	defer w.mu.RUnlock()

	topics := make([]string, 0, len(w.handlers))
	for topic := range w.handlers {
		topics = append(topics, topic)
	}
	return topics
}

func (w *Worker) handlerFor(topic string) TaskHandler {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.handlers[topic]
}

func normalizeWorkerConfig(cfg WorkerConfig) WorkerConfig {
	if cfg.ConsumerID == "" {
		cfg.ConsumerID = defaultConsumerID()
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 1
	}
	if cfg.MaxInflight <= 0 {
		cfg.MaxInflight = cfg.Concurrency
	}
	if cfg.LeaseDuration <= 0 {
		cfg.LeaseDuration = DefaultLeaseDuration
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = DefaultPollInterval
	}
	if cfg.LeaseExtendInterval <= 0 || cfg.LeaseExtendInterval >= cfg.LeaseDuration {
		cfg.LeaseExtendInterval = cfg.LeaseDuration / 2
	}
	cfg.LeaseExtendInterval = max(cfg.LeaseExtendInterval, time.Nanosecond)
	if cfg.RetryPolicy == nil {
		cfg.RetryPolicy = DefaultRetryPolicy()
	}
	if cfg.ShutdownTimeout <= 0 {
		cfg.ShutdownTimeout = 30 * time.Second
	}
	return cfg
}

func (w *Worker) observeLatency(task Task) {
	if task.CreatedAt.IsZero() {
		return
	}
	collector := w.config.MetricsObserver
	if collector == nil && w.queue != nil {
		collector = w.queue.collector()
	}
	if collector == nil {
		return
	}
	collector.ObserveMQ(context.Background(), "queue_latency", task.Topic, time.Since(task.CreatedAt), nil, false)
}

func (w *Worker) trackInflight(tasks []Task) {
	w.inflightMu.Lock()
	for _, task := range tasks {
		w.inflightTasks[taskClaim{task.ID, task.LeaseOwner}] = inflightTask{}
	}
	w.inflight.Add(int64(len(tasks)))
	w.inflightMu.Unlock()
}

func (w *Worker) beginHandler(task Task) bool {
	w.inflightMu.Lock()
	defer w.inflightMu.Unlock()
	if w.runCtx.Err() != nil {
		return false
	}
	key := taskClaim{task.ID, task.LeaseOwner}
	if entry, ok := w.inflightTasks[key]; ok {
		entry.executing = true
		w.inflightTasks[key] = entry
	}
	return true
}

func (w *Worker) endHandler(task Task) {
	w.inflightMu.Lock()
	defer w.inflightMu.Unlock()
	key := taskClaim{task.ID, task.LeaseOwner}
	if entry, ok := w.inflightTasks[key]; ok {
		entry.executing = false
		w.inflightTasks[key] = entry
	}
}

func (w *Worker) untrackInflight(claim taskClaim) {
	w.inflightMu.Lock()
	delete(w.inflightTasks, claim)
	w.inflightMu.Unlock()
}

func (w *Worker) releaseInflight(ctx context.Context) error {
	if w.queue == nil {
		return nil
	}
	// Concurrent Stop calls share handoff work without extending either caller's deadline.
	select {
	case w.cleanup <- struct{}{}:
		defer func() { <-w.cleanup }()
	case <-ctx.Done():
		return ctx.Err()
	}
	w.inflightMu.Lock()
	claims := make([]taskClaim, 0, len(w.inflightTasks))
	for claim, entry := range w.inflightTasks {
		if !entry.executing {
			claims = append(claims, claim)
		}
	}
	w.inflightMu.Unlock()

	var releaseErr error
	for _, claim := range claims {
		if err := ctx.Err(); err != nil {
			return errors.Join(releaseErr, err)
		}
		now := time.Now()
		err := w.queue.Release(ctx, claim.id, claim.owner, ReleaseOptions{
			RetryAt: now,
			Reason:  "worker shutdown",
			Now:     now,
		})
		if err != nil && !errors.Is(err, ErrLeaseLost) && !errors.Is(err, ErrTaskNotFound) {
			releaseErr = errors.Join(releaseErr, err)
			continue
		}
		w.untrackInflight(claim)
	}
	return releaseErr
}

func (w *Worker) closeTasks() {
	if w.tasksCh == nil {
		return
	}
	w.closeOnce.Do(func() {
		close(w.tasksCh)
	})
}

func (w *Worker) forceStop(ctx context.Context) error {
	if w.pollCancel != nil {
		w.pollCancel()
	}
	if w.runCancel != nil {
		w.runCancel()
	}
	// Wait for the last reservation before allowing handlers time to cooperate.
	if err := waitForWorkerSignal(ctx, w.pollDone); err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok {
		cooperate, cancel := context.WithTimeout(ctx, time.Until(deadline)/2)
		_ = waitForWorkerSignal(cooperate, w.workersDone)
		cancel()
	}
	return w.releaseInflight(ctx)
}

func (w *Worker) dedupeKey(task Task) string {
	key := task.DedupeKey
	if w.config.DedupeKeyFunc != nil {
		key = w.config.DedupeKeyFunc(task)
	} else if key == "" {
		key = task.ID
	}
	if strings.TrimSpace(key) == "" {
		return ""
	}
	// Keep both components distinct even with case-insensitive SQL collations
	// and adapters that trim whitespace. Never probe ambiguous legacy keys.
	return "mq2:" + hex.EncodeToString([]byte(task.TenantID)) + ":" + hex.EncodeToString([]byte(key))
}

func defaultConsumerID() string {
	host, _ := os.Hostname()
	return fmt.Sprintf("worker-%s-%d", host, os.Getpid())
}

func waitForWorkerSignal(ctx context.Context, done <-chan struct{}) error {
	if done == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return nil
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		d = DefaultPollInterval
	}
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
