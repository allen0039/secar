package tasks

import (
	"context"
	"errors"
	"sort"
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
}

// StartOptions carries per-task lifecycle hooks. Done, when non-nil, runs once
// after the operation reaches a terminal state; it must not block.
type StartOptions struct {
	Done func()
}

type Manager struct {
	mu      sync.RWMutex
	nextID  atomic.Uint64
	items   map[string]Operation
	cancels map[string]context.CancelFunc
	keys    map[string]string
	base    context.Context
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
	if ctx == nil {
		ctx = context.Background()
	}
	return &Manager{
		items:   make(map[string]Operation),
		cancels: make(map[string]context.CancelFunc),
		keys:    make(map[string]string),
		base:    ctx,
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
	id := time.Now().UTC().Format("20060102T150405") + "-" + m.newID()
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
		StartedAt: time.Now().UTC(),
	}
	m.items[id] = operation
	m.cancels[id] = cancel
	m.keys[key] = id
	m.mu.Unlock()

	go func() {
		progress := func(percent int, message string) {
			if percent < 0 {
				percent = 0
			}
			if percent > 99 && operation.State == StateRunning {
				percent = 99
			}
			m.update(id, func(item *Operation) {
				item.Progress = percent
				item.Message = message
			})
		}
		result, err := fn(ctx, progress)
		m.mu.Lock()
		item := m.items[id]
		item.FinishedAt = time.Now().UTC()
		switch {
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
	}()
	return &operation, nil
}

// pruneFinishedLocked keeps at most DefaultCompletedLimit finished operations.
// It must run with m.mu held. Oldest FinishedAt entries are removed first.
func (m *Manager) pruneFinishedLocked() {
	if len(m.items) <= DefaultCompletedLimit {
		return
	}
	type finishedItem struct {
		id string
		at time.Time
	}
	finished := make([]finishedItem, 0, len(m.items))
	for id, item := range m.items {
		if item.State == StateRunning {
			continue
		}
		finished = append(finished, finishedItem{id: id, at: item.FinishedAt})
	}
	excess := len(finished) - DefaultCompletedLimit
	if excess <= 0 {
		return
	}
	sort.Slice(finished, func(i, j int) bool { return finished[i].at.Before(finished[j].at) })
	for _, item := range finished[:excess] {
		delete(m.items, item.id)
	}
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
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].StartedAt.After(out[j].StartedAt)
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

func (m *Manager) newID() string {
	n := m.nextID.Add(1)
	const digits = "0123456789"
	value := []byte{digits[n%10]}
	for n = n / 10; n > 0; n /= 10 {
		value = append([]byte{digits[n%10]}, value...)
	}
	return string(value)
}
