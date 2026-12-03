package tasks

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

var ErrAlreadyRunning = errors.New("task already running")

type State string

const (
	StateRunning   State = "running"
	StateSucceeded State = "succeeded"
	StateFailed    State = "failed"
	StateCanceled  State = "canceled"
)

type Operation struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	Label      string    `json:"label"`
	State      State     `json:"state"`
	Message    string    `json:"message"`
	Progress   int       `json:"progress"`
	Result     any       `json:"result,omitempty"`
	Error      string    `json:"error,omitempty"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at,omitempty"`
	quiet      bool
}

// StartOptions carries per-task lifecycle hooks. Done, when non-nil, runs once
// after the operation reaches a terminal state; it must not block.
type StartOptions struct {
	Done               func()
	QuietUntilProgress bool
}

type Manager struct {
	mu      sync.RWMutex
	nextID  atomic.Uint64
	items   map[string]Operation
	logs    map[string]*timeline
	cancels map[string]context.CancelFunc
	keys    map[string]string
	base    context.Context
	prefix  string
	archive func(Log) error
}

// DefaultCompletedLimit is how many finished operations are kept for the task
// center. Running operations are never evicted.
const DefaultCompletedLimit = 200

func NewManager() *Manager {
	return NewManagerWithContext(context.Background())
}

// NewManagerWithContext binds every started task to a parent context so a
// graceful shutdown cancels in-flight work instead of leaking goroutines.
func NewManagerWithContext(ctx context.Context) *Manager {
	return NewManagerWithHistory(ctx, nil)
}

func NewManagerWithHistory(ctx context.Context, archive func(Log) error) *Manager {
	if ctx == nil {
		ctx = context.Background()
	}
	var salt [8]byte
	_, _ = rand.Read(salt[:])
	return &Manager{
		items:   make(map[string]Operation),
		logs:    make(map[string]*timeline),
		cancels: make(map[string]context.CancelFunc),
		keys:    make(map[string]string),
		base:    ctx,
		prefix:  hex.EncodeToString(salt[:]),
		archive: archive,
	}
}

type reporterKey struct{}

func Report(ctx context.Context, percent int, message string) {
	if report, ok := ctx.Value(reporterKey{}).(func(int, string)); ok {
		report(percent, message)
	}
}

func (m *Manager) Start(key, kind, label string, timeout time.Duration, fn func(context.Context, func(int, string)) (any, error)) (*Operation, error) {
	return m.StartWithOptions(key, kind, label, timeout, fn, StartOptions{})
}

func (m *Manager) StartWithOptions(key, kind, label string, timeout time.Duration, fn func(context.Context, func(int, string)) (any, error), options StartOptions) (*Operation, error) {
	if m == nil {
		return nil, errors.New("task manager is unavailable")
	}
	m.mu.Lock()
	if id, ok := m.keys[key]; ok {
		if item, exists := m.items[id]; exists && item.State == StateRunning {
			m.mu.Unlock()
			return nil, ErrAlreadyRunning
		}
	}
	started := time.Now().UTC()
	id := started.Format("20060102T150405") + "-" + m.prefix + "-" + strconv.FormatUint(m.nextID.Add(1), 10)
	base := m.base
	if base == nil {
		base = context.Background()
	}
	ctx := base
	cancel := func() {}
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, timeout)
	} else {
		ctx, cancel = context.WithCancel(ctx)
	}
	operation := Operation{
		ID:        id,
		Kind:      kind,
		Label:     label,
		State:     StateRunning,
		Message:   "starting",
		StartedAt: started,
		quiet:     options.QuietUntilProgress,
	}
	line := &timeline{}
	line.record(started, "started", 0, operation.Message)
	m.items[id] = operation
	m.logs[id] = line
	m.cancels[id] = cancel
	m.keys[key] = id
	m.mu.Unlock()

	go func() {
		progress := func(percent int, message string) {
			m.update(id, func(item *Operation) {
				item.Progress = min(99, max(0, percent))
				item.Message = LogText(message)
				item.quiet = false
				line.record(time.Now().UTC(), "progress", item.Progress, item.Message)
			})
		}
		result, err := fn(context.WithValue(ctx, reporterKey{}, progress), progress)
		m.mu.Lock()
		item := m.items[id]
		item.FinishedAt = time.Now().UTC()
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			item.State = StateCanceled
			item.Message = "timed out"
			item.Error = "task timed out"
		case ctx.Err() != nil:
			item.State = StateCanceled
			item.Message = "canceled"
			item.Error = "task canceled"
		case err != nil:
			item.State = StateFailed
			item.Message = "failed"
			item.Error = err.Error()
		default:
			item.State = StateSucceeded
			item.Message = "completed"
			item.Progress = 100
			item.Result = result
		}
		if item.State != StateSucceeded {
			item.quiet = false
		}
		line.record(item.FinishedAt, string(item.State), item.Progress, item.Message)
		var log Log
		if m.archive != nil && !item.quiet {
			log = line.snapshot(item)
		}
		m.items[id] = item
		delete(m.cancels, id)
		if m.keys[key] == id {
			delete(m.keys, key)
		}
		m.pruneFinishedLocked()
		m.mu.Unlock()
		cancel()
		if options.Done != nil {
			options.Done()
		}
		if log.Task.ID != "" && m.archive(log) == nil {
			m.mu.Lock()
			delete(m.logs, id)
			m.mu.Unlock()
		}
	}()
	return &operation, nil
}

// pruneFinishedLocked caps visible history and retains a small separate cache
// of quiet results for scheduler callers. It must run with m.mu held.
func (m *Manager) pruneFinishedLocked() {
	var finished, quiet []Operation
	for _, item := range m.items {
		if item.State == StateRunning {
			continue
		}
		if item.quiet {
			quiet = append(quiet, item)
		} else {
			finished = append(finished, item)
		}
	}
	prune := func(items []Operation, limit int) {
		excess := len(items) - limit
		if excess <= 0 {
			return
		}
		sort.Slice(items, func(left, right int) bool { return items[left].FinishedAt.Before(items[right].FinishedAt) })
		for _, item := range items[:excess] {
			delete(m.items, item.ID)
			delete(m.logs, item.ID)
		}
	}
	prune(finished, DefaultCompletedLimit)
	prune(quiet, 16)
}

// CompletedCount reports how many finished operations are retained. It exists
// for tests and for future operational endpoints.
func (m *Manager) CompletedCount() int {
	if m == nil {
		return 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	count := 0
	for _, item := range m.items {
		if item.State != StateRunning {
			count++
		}
	}
	return count
}

func (m *Manager) Get(id string) (*Operation, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	item, ok := m.items[id]
	if !ok {
		return nil, false
	}
	return &item, true
}

func (m *Manager) Log(id string) (Log, bool) {
	if m == nil {
		return Log{}, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if line, ok := m.logs[id]; ok {
		return line.snapshot(m.items[id]), true
	}
	return Log{}, false
}

func (m *Manager) RestoreHistory(operations []Operation) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, operation := range operations {
		if _, exists := m.items[operation.ID]; !exists && operation.State != StateRunning {
			m.items[operation.ID] = operation
		}
	}
	m.pruneFinishedLocked()
}

// Wait blocks until the operation reaches a terminal state or ctx is done.
// It is used by scheduled jobs that need the result of a task-guarded run.
func (m *Manager) Wait(ctx context.Context, id string) (Operation, error) {
	if m == nil {
		return Operation{}, errors.New("task manager is unavailable")
	}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		m.mu.RLock()
		item, ok := m.items[id]
		m.mu.RUnlock()
		if !ok {
			return Operation{}, errors.New("task not found")
		}
		if item.State != StateRunning {
			return item, nil
		}
		select {
		case <-ctx.Done():
			return item, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (m *Manager) Recent(limit int) []Operation {
	if m == nil {
		return nil
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Operation, 0, len(m.items))
	for _, item := range m.items {
		if !item.quiet {
			out = append(out, item)
		}
	}
	sort.Slice(out, func(left, right int) bool {
		if (out[left].State == StateRunning) != (out[right].State == StateRunning) {
			return out[left].State == StateRunning
		}
		return out[left].StartedAt.After(out[right].StartedAt)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (m *Manager) Cancel(id string) bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	cancel, ok := m.cancels[id]
	m.mu.RUnlock()
	if ok {
		cancel()
	}
	return ok
}

// CancelAll cancels every running operation. It is used on shutdown so tasks
// stop promptly instead of outliving the HTTP server.
func (m *Manager) CancelAll() {
	if m == nil {
		return
	}
	m.mu.RLock()
	cancels := make([]context.CancelFunc, 0, len(m.cancels))
	for _, cancel := range m.cancels {
		cancels = append(cancels, cancel)
	}
	m.mu.RUnlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func (m *Manager) update(id string, mutate func(*Operation)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	item, ok := m.items[id]
	if !ok || item.State != StateRunning {
		return
	}
	mutate(&item)
	m.items[id] = item
}
