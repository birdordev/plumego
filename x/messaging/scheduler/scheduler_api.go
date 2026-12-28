package scheduler

import (
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"time"

	"github.com/birdordev/plumego/log"
)

// AddCron registers a cron job.
// Supports standard cron syntax, @descriptors (@hourly, @daily, etc.), and @every duration.
// Examples:
//   - "0 * * * *"  - every hour
//   - "@daily"     - every day at midnight
//   - "@every 5m"  - every 5 minutes
//
// An empty id generates an opaque job ID.
func (s *Scheduler) AddCron(id JobID, spec string, task TaskFunc, opts ...JobOption) (JobID, error) {
	parsed, err := ParseCronSpec(spec)
	if err != nil {
		return "", err
	}
	return s.addJob(id, jobKindCron, task, parsed, time.Time{}, false, opts...)
}

// AddCronWithLocation registers a cron job with a specific timezone.
// This allows scheduling jobs in timezones other than UTC.
// Example: AddCronWithLocation("daily-report", "0 9 * * *", task, time.FixedZone("EST", -5*3600))
// An empty id generates an opaque job ID.
func (s *Scheduler) AddCronWithLocation(id JobID, spec string, task TaskFunc, location *time.Location, opts ...JobOption) (JobID, error) {
	if location == nil {
		location = time.UTC
	}
	parsed, err := ParseCronSpecWithLocation(spec, location)
	if err != nil {
		return "", err
	}
	return s.addJob(id, jobKindCron, task, parsed, time.Time{}, false, opts...)
}

// Schedule registers a job to run at a specific time.
// An empty id generates an opaque job ID.
func (s *Scheduler) Schedule(id JobID, runAt time.Time, task TaskFunc, opts ...JobOption) (JobID, error) {
	if runAt.IsZero() {
		return "", ErrRunAtRequired
	}
	return s.addJob(id, jobKindDelay, task, CronSpec{}, runAt, false, opts...)
}

// Delay registers a job to run after the specified delay.
// An empty id generates an opaque job ID.
func (s *Scheduler) Delay(id JobID, delay time.Duration, task TaskFunc, opts ...JobOption) (JobID, error) {
	return s.Schedule(id, s.clock.Now().Add(delay), task, opts...)
}

// TriggerNow immediately queues a job for execution regardless of its next
// scheduled time. For cron jobs the normal schedule is not affected; the job
// will also run at its next cron-calculated time. For delay jobs the
// behaviour is equivalent to re-running an already-queued job.
//
// Returns ErrJobNotFound if the job does not exist, ErrSchedulerClosed if
// the scheduler has been stopped.
func (s *Scheduler) TriggerNow(id JobID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrSchedulerClosed
	}
	j, exists := s.jobs[id]
	if !exists || j.canceled.Load() {
		return ErrJobNotFound
	}
	// Delay jobs are one-shot; reject TriggerNow once they've completed.
	if j.kind == jobKindDelay && j.state == JobStateCompleted {
		return fmt.Errorf("scheduler: delay job %q has already completed", id)
	}
	if j.paused.Load() {
		return fmt.Errorf("scheduler: job %q is paused", id)
	}
	invalidateExisting := j.kind == jobKindDelay
	s.pushScheduleItemLocked(j, s.clock.Now(), invalidateExisting)
	s.wakeScheduler()
	return nil
}

// UpdateCron updates the cron expression of a registered cron job.
// The new schedule takes effect immediately; the next run time is recalculated
// from now. Returns ErrJobNotFound if the job does not exist or is not a cron
// job. Returns an error if the new expression cannot be parsed.
func (s *Scheduler) UpdateCron(id JobID, spec string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrSchedulerClosed
	}
	j, exists := s.jobs[id]
	if !exists || j.canceled.Load() {
		return ErrJobNotFound
	}
	if j.kind != jobKindCron {
		return fmt.Errorf("scheduler: job %q is not a cron job", id)
	}
	parsed, err := ParseCronSpecWithLocation(spec, j.cron.location)
	if err != nil {
		return err
	}
	next := parsed.Next(s.clock.Now())
	if next.IsZero() {
		return fmt.Errorf("%w: new spec %q yields no future run time", ErrInvalidCronExpr, spec)
	}
	j.cron = parsed
	j.cronExpr = parsed.Expr()
	j.runAt = next
	if !j.paused.Load() {
		s.pushScheduleItemLocked(j, next, true)
		s.wakeScheduler()
	}
	return nil
}

// Cancel stops the job locally and returns true when any persisted entry was
// also removed. It returns false for a missing job or a failed store deletion.
// Retry a failed deletion by calling Cancel again. Restarting before it
// succeeds may restore the still-persisted job.
func (s *Scheduler) Cancel(id JobID) bool {
	var failures []terminalCleanupFailure
	s.mu.Lock()
	j, ok := s.jobs[id]
	if !ok {
		s.mu.Unlock()
		return false
	}
	first := j.state != JobStateCanceled
	if first {
		s.setJobCanceledLocked(j)
	}

	var err error
	if s.store != nil {
		err = s.store.Delete(id)
	}
	if first {
		s.finishJobCancellationLocked(id, j, &failures)
	}
	s.unlockAndReportCleanup(&failures)

	if err != nil && s.logger != nil {
		s.logger.Error("scheduler delete canceled job failed", log.Fields{
			"job_id_hash": fmt.Sprintf("%x", sha256.Sum256([]byte(id))),
			"error_type":  fmt.Sprintf("%T", err),
		})
	}
	return err == nil
}

// Pause marks a job as paused.
func (s *Scheduler) Pause(id JobID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok {
		return false
	}
	j.paused.Store(true)
	return true
}

// Resume unpauses a job and schedules its next run when its dependencies are ready.
func (s *Scheduler) Resume(id JobID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok || j.canceled.Load() {
		return false
	}
	if !j.paused.Load() {
		return true
	}
	s.resumeJobLocked(j)
	return true
}

// PauseByGroup pauses all jobs in the specified group.
// Returns the number of jobs paused.
func (s *Scheduler) PauseByGroup(group string) int {
	if group == "" {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applyBatchLocked(
		func(_ JobID, j *job) bool { return j.options.Group == group && !j.paused.Load() },
		func(_ JobID, j *job) { j.paused.Store(true) },
	)
}

// PauseByTags pauses all jobs that have ALL of the specified tags.
// Returns the number of jobs paused.
func (s *Scheduler) PauseByTags(tags ...string) int {
	if len(tags) == 0 {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applyBatchLocked(
		func(_ JobID, j *job) bool { return hasAllTags(j.options.Tags, tags) && !j.paused.Load() },
		func(_ JobID, j *job) { j.paused.Store(true) },
	)
}

// ResumeByGroup unpauses jobs in the group and schedules those with ready dependencies.
// Returns the number of jobs resumed.
func (s *Scheduler) ResumeByGroup(group string) int {
	if group == "" {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applyBatchLocked(
		func(_ JobID, j *job) bool { return j.options.Group == group && j.paused.Load() && !j.canceled.Load() },
		func(_ JobID, j *job) { s.resumeJobLocked(j) },
	)
}

// ResumeByTags unpauses jobs matching all tags and schedules those with ready dependencies.
// Returns the number of jobs resumed.
func (s *Scheduler) ResumeByTags(tags ...string) int {
	if len(tags) == 0 {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applyBatchLocked(
		func(_ JobID, j *job) bool {
			return hasAllTags(j.options.Tags, tags) && j.paused.Load() && !j.canceled.Load()
		},
		func(_ JobID, j *job) { s.resumeJobLocked(j) },
	)
}

// CancelByGroup cancels all jobs in the specified group.
// Returns the number of jobs canceled.
func (s *Scheduler) CancelByGroup(group string) int {
	if group == "" {
		return 0
	}
	var failures []terminalCleanupFailure
	s.mu.Lock()
	defer s.unlockAndReportCleanup(&failures)
	return s.applyBatchLocked(
		func(_ JobID, j *job) bool { return j.options.Group == group },
		func(id JobID, j *job) { s.cancelJobLocked(id, j, &failures) },
	)
}

// CancelByTags cancels all jobs that have ALL of the specified tags.
// Returns the number of jobs canceled.
func (s *Scheduler) CancelByTags(tags ...string) int {
	if len(tags) == 0 {
		return 0
	}
	var failures []terminalCleanupFailure
	s.mu.Lock()
	defer s.unlockAndReportCleanup(&failures)
	return s.applyBatchLocked(
		func(_ JobID, j *job) bool { return hasAllTags(j.options.Tags, tags) },
		func(id JobID, j *job) { s.cancelJobLocked(id, j, &failures) },
	)
}

// applyBatchLocked iterates all jobs and applies mutator to matched jobs.
// s.mu must be held by caller.
func (s *Scheduler) applyBatchLocked(match func(JobID, *job) bool, mutate func(JobID, *job)) int {
	if match == nil || mutate == nil {
		return 0
	}
	count := 0
	for id, j := range s.jobs {
		if !match(id, j) {
			continue
		}
		mutate(id, j)
		count++
	}
	return count
}

// hasAllTags checks if jobTags contains all of the required tags.
func hasAllTags(jobTags, required []string) bool {
	if len(required) == 0 {
		return false
	}
	tagSet := make(map[string]bool, len(jobTags))
	for _, tag := range jobTags {
		tagSet[tag] = true
	}
	for _, req := range required {
		if !tagSet[req] {
			return false
		}
	}
	return true
}

func (s *Scheduler) addJob(id JobID, kind jobKind, task TaskFunc, spec CronSpec, runAt time.Time, restoring bool, opts ...JobOption) (JobID, error) {
	if task == nil {
		return "", ErrTaskNil
	}
	if id == "" {
		id = JobID("job-" + rand.Text())
	}
	jobOpts := resolveJobOptions(opts)

	var persistErr error
	var failures []terminalCleanupFailure
	s.mu.Lock()
	defer func() {
		s.unlockAndReportCleanup(&failures)
		if persistErr != nil && s.logger != nil {
			s.logger.Error("scheduler persist job failed", log.Fields{
				"job_id":       id,
				"failure_code": schedulerFailureCode(persistErr),
			})
		}
	}()
	if s.closed {
		return "", ErrSchedulerClosed
	}
	var existing *job
	if current, exists := s.jobs[id]; exists {
		existing = current
		// A List snapshot can predate a concurrent registration or cancellation.
		if restoring {
			return id, nil
		}
		if !jobOpts.Replace && !existing.canceled.Load() {
			return "", ErrJobExists
		}
	}

	j, err := s.prepareJobLocked(id, kind, task, spec, runAt, jobOpts)
	if err != nil {
		return "", err
	}

	if err := s.validateDependenciesLocked(id, jobOpts.Dependencies); err != nil {
		return "", err
	}
	if !restoring {
		persistErr = s.prepareStorageLocked(j, existing)
		if persistErr != nil && (s.requiredStore || existing != nil) {
			return "", persistErr
		}
	}
	if existing != nil {
		s.cancelLocalLocked(id, existing, &failures)
	}
	s.jobs[id] = j

	s.indexJobLocked(j)
	return id, nil
}

func (s *Scheduler) prepareJobLocked(id JobID, kind jobKind, task TaskFunc, spec CronSpec, runAt time.Time, jobOpts JobOptions) (*job, error) {
	j := &job{
		id:          id,
		kind:        kind,
		cron:        spec,
		runAt:       runAt,
		fn:          task,
		options:     jobOpts,
		nextAttempt: 1,
	}
	if kind == jobKindCron {
		j.runAt = spec.Next(s.clock.Now())
		if j.runAt.IsZero() {
			return nil, fmt.Errorf("%w: spec %q yields no future run time", ErrInvalidCronExpr, spec.Expr())
		}
		j.cronExpr = spec.Expr()
	}
	if kind == jobKindDelay && runAt.Before(s.clock.Now()) {
		j.runAt = s.clock.Now()
	}
	j.paused.Store(jobOpts.Paused)
	s.setJobStateLocked(j, JobStateQueued)
	return j, nil
}

func (s *Scheduler) indexJobLocked(j *job) {
	jobOpts, id := j.options, j.id
	// Build dependents map (reverse mapping)
	for _, depID := range jobOpts.Dependencies {
		s.dependents[depID] = append(s.dependents[depID], id)
	}

	if !s.scheduleDependentIfReadyLocked(j) && len(jobOpts.Dependencies) > 0 {
		// Job has dependencies, will be triggered when dependencies complete
		if s.logger != nil {
			s.logger.Info("job has dependencies, waiting for completion", log.Fields{
				"job_id":       id,
				"dependencies": jobOpts.Dependencies,
			})
		}
	}
}

// Save replaces a record by ID. Deleting the old record first would lose it
// if Save failed. Converting to a local job must remove its durable predecessor.
func (s *Scheduler) prepareStorageLocked(j, existing *job) error {
	if j.kind == jobKindDelay {
		if s.requiredStore && s.store == nil {
			return ErrStoreUnavailable
		}
		if j.options.TaskName != "" {
			return s.persistJobLocked(j)
		}
		if s.requiredStore {
			return ErrTaskNameEmpty
		}
	}
	if existing != nil {
		return s.deleteTerminalJobLocked(existing)
	}
	return nil
}

func (s *Scheduler) pushScheduleLocked(j *job, runAt time.Time) {
	if j != nil && !j.canceled.Load() {
		s.setJobStateIfIdleLocked(j, JobStateScheduled)
	}
	s.pushScheduleItemLocked(j, runAt, true)
	s.wakeScheduler()
}

func (s *Scheduler) pushScheduleItemLocked(j *job, runAt time.Time, invalidateExisting bool) {
	if j == nil {
		return
	}
	if invalidateExisting {
		j.scheduleVersion++
		s.queue.setPlanned(j, runAt)
		return
	}
	s.queue.PushSchedule(&scheduleItem{runAt: runAt, job: j})
}

// ListDeadLetters returns all dead letter entries.
// Returns nil if DLQ is not enabled.
func (s *Scheduler) ListDeadLetters() []DeadLetterEntry {
	if s.dlq == nil {
		return nil
	}
	return s.dlq.List()
}

// GetDeadLetter retrieves a specific dead letter entry.
// Returns nil if DLQ is not enabled or entry not found.
func (s *Scheduler) GetDeadLetter(jobID JobID) (*DeadLetterEntry, bool) {
	if s.dlq == nil {
		return nil, false
	}
	return s.dlq.Get(jobID)
}

// DeleteDeadLetter removes a dead letter entry.
// Returns false if DLQ is not enabled or entry not found.
func (s *Scheduler) DeleteDeadLetter(jobID JobID) bool {
	if s.dlq == nil {
		return false
	}
	return s.dlq.Delete(jobID)
}

// ClearDeadLetters removes all dead letter entries.
// Returns the number of entries cleared.
func (s *Scheduler) ClearDeadLetters() int {
	if s.dlq == nil {
		return 0
	}
	return s.dlq.Clear()
}

// RequeueDeadLetter retries a job from the dead letter queue.
// The job must be re-registered with the same ID using AddCron or Delay.
// Returns ErrJobNotFound if the entry doesn't exist in DLQ.
func (s *Scheduler) RequeueDeadLetter(jobID JobID, task TaskFunc, opts ...JobOption) (JobID, error) {
	if s.dlq == nil {
		return "", ErrJobNotFound
	}

	entry, exists := s.dlq.Get(jobID)
	if !exists {
		return "", ErrJobNotFound
	}

	// Re-add the job as a delay task with immediate execution.
	// Copy opts to avoid mutating the caller's slice.
	allOpts := make([]JobOption, len(opts)+1)
	copy(allOpts, opts)
	allOpts[len(opts)] = ReplaceExisting()
	id, err := s.Delay(entry.JobID, 0, task, allOpts...)
	if err != nil {
		return "", err
	}
	// Remove from DLQ only after the job has been successfully re-registered.
	s.dlq.Delete(jobID)
	return id, nil
}

// DeadLetterQueueSize returns the current size of the dead letter queue.
// Returns 0 if DLQ is not enabled.
func (s *Scheduler) DeadLetterQueueSize() int {
	if s.dlq == nil {
		return 0
	}
	return s.dlq.Size()
}

func (s *Scheduler) validateDependenciesLocked(id JobID, dependencies []JobID) error {
	for _, depID := range dependencies {
		if depID == id {
			return ErrSelfDependency
		}
		if _, exists := s.jobs[depID]; !exists {
			return fmt.Errorf("%w: %s", ErrDependencyNotFound, depID)
		}
	}
	if s.wouldCreateDependencyCycleLocked(id, dependencies) {
		return fmt.Errorf("%w: %s", ErrDependencyCycle, id)
	}
	return nil
}

func resolveJobOptions(opts []JobOption) JobOptions {
	options := defaultJobOptions()
	for _, opt := range opts {
		if opt != nil {
			opt(&options)
		}
	}
	return options
}
