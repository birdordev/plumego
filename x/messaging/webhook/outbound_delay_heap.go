package webhook

import (
	"container/heap"
	"context"
	"sync"
	"time"
)

type delayedItem struct {
	at   time.Time
	task Task
	idx  int
}

type delayHeap []*delayedItem

func (h delayHeap) Len() int           { return len(h) }
func (h delayHeap) Less(i, j int) bool { return h[i].at.Before(h[j].at) }
func (h delayHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i]; h[i].idx = i; h[j].idx = j }
func (h *delayHeap) Push(x any)        { it := x.(*delayedItem); it.idx = len(*h); *h = append(*h, it) }
func (h *delayHeap) Pop() any {
	old := *h
	n := len(old) - 1
	it := old[n]
	old[n] = nil
	*h = old[:n]
	return it
}
func (h delayHeap) Peek() *delayedItem {
	if len(h) == 0 {
		return nil
	}
	return h[0]
}

type DelayScheduler struct {
	onDrop   func()
	mu       sync.Mutex
	h        delayHeap
	wake     chan struct{}
	lifetime context.Context
	cancel   context.CancelFunc
	queue    *Queue
}

func NewDelayScheduler(q *Queue) *DelayScheduler {
	ctx, cancel := context.WithCancel(context.Background())
	ds := &DelayScheduler{
		h:        make(delayHeap, 0),
		wake:     make(chan struct{}, 1),
		lifetime: ctx,
		cancel:   cancel,
		queue:    q,
	}
	heap.Init(&ds.h)
	return ds
}

func (d *DelayScheduler) Schedule(at time.Time, task Task) {
	d.mu.Lock()
	heap.Push(&d.h, &delayedItem{at: at, task: task})
	d.mu.Unlock()
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

func (d *DelayScheduler) Run(ctx context.Context) {
	if d.lifetime.Err() != nil {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(d.lifetime, cancel)
	defer stop()
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	for ctx.Err() == nil {
		var due <-chan time.Time
		if wait := d.nextWaitDuration(); wait >= 0 {
			// A deadline reached before Run or while processing another task
			// still needs an immediate timer event.
			timer.Reset(wait)
			due = timer.C
		}
		select {
		case <-ctx.Done():
			return
		case <-d.wake:
			timer.Stop()
		case <-due:
			d.flushDue(ctx)
		}
	}
}

func (d *DelayScheduler) Stop() {
	d.cancel()
}

func (d *DelayScheduler) nextWaitDuration() time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	it := d.h.Peek()
	if it == nil {
		return -1 // Wait for Schedule.
	}
	now := time.Now().UTC()
	if !it.at.After(now) {
		return 0
	}
	return it.at.Sub(now)
}

func (d *DelayScheduler) flushDue(ctx context.Context) {
	for ctx.Err() == nil {
		d.mu.Lock()
		it := d.h.Peek()
		if it == nil {
			d.mu.Unlock()
			return
		}
		now := time.Now().UTC()
		if it.at.After(now) {
			d.mu.Unlock()
			return
		}
		heap.Pop(&d.h)
		d.mu.Unlock()

		if err := d.queue.Enqueue(ctx, it.task); err != nil {
			if ctx.Err() != nil {
				d.Schedule(it.at, it.task)
				return
			}
			if d.onDrop != nil {
				d.onDrop()
			}
		}
	}
}
