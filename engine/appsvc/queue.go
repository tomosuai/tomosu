// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package appsvc

import (
	"context"
	"sync"
	"time"
)

// GitHub gives a webhook 10 seconds to be answered. Work that calls GitHub
// back (setup pull requests, permission checks, starting workflows) runs off
// the request, on a small bounded queue: when it is full, new work is
// dropped and logged, and the webhook is still answered at once.
const (
	defaultWorkers   = 4
	defaultQueueSize = 256
	// jobTimeout bounds one piece of work (a setup event opens at most
	// SetupPRLimit pull requests, a handful of calls each).
	jobTimeout = 10 * time.Minute
	// drainGrace is how long a stopping service lets queued work finish
	// before it cancels what is left.
	drainGrace = 30 * time.Second
)

type job struct {
	name string
	run  func(context.Context)
}

type workQueue struct {
	jobs   chan job
	ctx    context.Context
	cancel context.CancelFunc
	logf   func(string, ...any)
	wg     sync.WaitGroup

	mu      sync.Mutex
	idleC   *sync.Cond
	pending int
	closed  bool
	once    sync.Once
}

func newWorkQueue(workers, size int, logf func(string, ...any)) *workQueue {
	if workers <= 0 {
		workers = defaultWorkers
	}
	if size <= 0 {
		size = defaultQueueSize
	}
	ctx, cancel := context.WithCancel(context.Background())
	q := &workQueue{jobs: make(chan job, size), ctx: ctx, cancel: cancel, logf: logf}
	q.idleC = sync.NewCond(&q.mu)
	for range workers {
		q.wg.Add(1)
		go q.work()
	}
	return q
}

// add queues fn without waiting. It reports false, and drops the work, when
// the queue is full or stopped.
func (q *workQueue) add(name string, fn func(context.Context)) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		q.logf("%s: dropped, the service is stopping", name)
		return false
	}
	select {
	case q.jobs <- job{name: name, run: fn}:
		q.pending++
		return true
	default:
		q.logf("%s: dropped, the work queue is full (%d waiting)", name, cap(q.jobs))
		return false
	}
}

func (q *workQueue) work() {
	defer q.wg.Done()
	for j := range q.jobs {
		q.runOne(j)
	}
}

func (q *workQueue) runOne(j job) {
	defer func() {
		if r := recover(); r != nil {
			q.logf("%s: failed: %v", j.name, r)
		}
		q.mu.Lock()
		q.pending--
		q.idleC.Broadcast()
		q.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(q.ctx, jobTimeout)
	defer cancel()
	j.run(ctx)
}

// wait blocks until no work is queued or running (tests).
func (q *workQueue) wait() {
	q.mu.Lock()
	defer q.mu.Unlock()
	for q.pending > 0 {
		q.idleC.Wait()
	}
}

// close stops taking work, lets queued work finish for up to grace, then
// cancels what is left and waits for the workers to return.
func (q *workQueue) close(grace time.Duration) {
	q.once.Do(func() {
		q.mu.Lock()
		q.closed = true
		close(q.jobs)
		q.mu.Unlock()
		done := make(chan struct{})
		go func() { q.wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(grace):
			q.logf("work queue: stopping, cancelling unfinished work")
			q.cancel()
			<-done
		}
		q.cancel()
	})
}
