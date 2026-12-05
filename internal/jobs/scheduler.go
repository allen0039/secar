// Package jobs owns the in-process periodic job lifecycle. A single mgbd
// instance is assumed; PostgreSQL does not provide leader election.
package jobs

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"mgb-light/internal/proxy"
)

type Job struct {
	Name     string
	Interval func() time.Duration
	Run      func(context.Context) error
	next     time.Time
	running  atomic.Bool
}

type Scheduler struct {
	mu     sync.Mutex
	jobs   []*Job
	logger *slog.Logger
	cancel context.CancelFunc
	done   chan struct{}
	wg     sync.WaitGroup
}

func New(logger *slog.Logger) *Scheduler {
	if logger == nil {
		logger = slog.Default()
	}
	return &Scheduler{logger: logger}
}

func (s *Scheduler) Add(name string, interval func() time.Duration, run func(context.Context) error) {
	if s == nil || run == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jobs = append(s.jobs, &Job{Name: name, Interval: interval, Run: run})
}

func (s *Scheduler) Start() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.cancel != nil {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.done = make(chan struct{})
	now := time.Now()
	for _, job := range s.jobs {
		job.next = now.Add(15 * time.Second)
	}
	s.mu.Unlock()
	go s.loop(ctx)
	s.logger.Info("scheduler started", "registered_jobs", len(s.jobs))
}

func (s *Scheduler) loop(ctx context.Context) {
	defer close(s.done)
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.tick(ctx, now)
		}
	}
}

func (s *Scheduler) tick(ctx context.Context, now time.Time) {
	s.mu.Lock()
	jobs := append([]*Job(nil), s.jobs...)
	s.mu.Unlock()
	for _, job := range jobs {
		if now.Before(job.next) || !job.running.CompareAndSwap(false, true) {
			continue
		}
		interval := job.Interval()
		if interval <= 0 {
			job.running.Store(false)
			// Settings can be changed in the console at any time; poll again in
			// a minute instead of five so enabling a job feels immediate.
			job.next = now.Add(time.Minute)
			continue
		}
		job.next = now.Add(interval)
		// Register before the goroutine starts so Stop's wg.Wait cannot observe
		// zero while a job is about to begin.
		s.wg.Add(1)
		go func(job *Job) {
			defer job.running.Store(false)
			defer s.wg.Done()
			if err := job.Run(ctx); err != nil && ctx.Err() == nil {
				s.logger.Warn("scheduled job failed", "job", job.Name,
					"error", proxy.RedactText(err.Error()))
			}
		}(job)
	}
}

// Stop cancels scheduled work and waits for every in-flight run to finish.
// Waiting matters for graceful shutdown: a job still writing to the database
// when the process exits would leave a partial run row behind.
func (s *Scheduler) Stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	cancel := s.cancel
	done := s.done
	s.cancel = nil
	s.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	if done != nil {
		<-done
	}
	// Wait for in-flight jobs, but never hang shutdown forever: a job that
	// ignores its context is abandoned after the grace period.
	finished := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(gracePeriod):
		s.logger.Warn("scheduler stop timed out waiting for in-flight jobs")
	}
	s.logger.Info("scheduler stopped")
}

// gracePeriod bounds how long Stop waits for a job that ignores cancellation.
const gracePeriod = 30 * time.Second
