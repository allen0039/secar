package javdbguard

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mgb-light/internal/fetch"
)

type stubDoer struct {
	fn func(context.Context, fetch.Request) (*fetch.Response, error)
}

func (s *stubDoer) Do(ctx context.Context, req fetch.Request) (*fetch.Response, error) {
	return s.fn(ctx, req)
}

func okResponse() *fetch.Response {
	return &fetch.Response{Status: http.StatusOK, Kind: fetch.OK, Body: []byte("ok")}
}

func TestGuardSerializesConcurrentRequestsAcrossChannels(t *testing.T) {
	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	doer := &stubDoer{fn: func(ctx context.Context, req fetch.Request) (*fetch.Response, error) {
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		inFlight.Add(-1)
		return okResponse(), nil
	}}
	guard := New(doer, Options{
		MinInterval: 1 * time.Millisecond,
		PerMinuteLimit: 20,
		PerHourLimit:   60,
		Now:            time.Now,
		Sleep:          func(context.Context, time.Duration) error { return nil },
		Jitter:         func(time.Duration) time.Duration { return 0 },
	})

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			source := "javdb"
			if idx%2 == 1 {
				source = "javdbapi"
			}
			if _, err := guard.Do(context.Background(), fetch.Request{SourceID: source, URL: "https://javdb.test"}); err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if got := maxInFlight.Load(); got != 1 {
		t.Fatalf("max in-flight requests = %d, want 1", got)
	}
}

func TestGuardPacingAddsMinIntervalAndJitter(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	var sleeps []time.Duration
	guard := New(&stubDoer{fn: func(context.Context, fetch.Request) (*fetch.Response, error) {
		return okResponse(), nil
	}}, Options{
		MinInterval:    5 * time.Second,
		JitterMin:      1500 * time.Millisecond,
		JitterMax:      3500 * time.Millisecond,
		PerMinuteLimit: 5,
		PerHourLimit:   60,
		Now:            func() time.Time { return now },
		Sleep: func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			now = now.Add(d)
			return nil
		},
		Jitter: func(max time.Duration) time.Duration {
			return 500 * time.Millisecond
		},
	})

	for i := 0; i < 3; i++ {
		if _, err := guard.Get(context.Background(), fetch.Request{SourceID: "javdb", URL: "https://javdb.test"}); err != nil {
			t.Fatal(err)
		}
	}
	if len(sleeps) != 2 {
		t.Fatalf("sleeps = %v, want 2 delays after first call", sleeps)
	}
	for i, got := range sleeps {
		if got != 7*time.Second {
			t.Fatalf("sleep[%d] = %s, want 7s (5s + 1.5s + 0.5s)", i, got)
		}
	}
}

func TestGuardEnforcesMinuteAndHourQuotas(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	guard := New(&stubDoer{fn: func(context.Context, fetch.Request) (*fetch.Response, error) {
		return okResponse(), nil
	}}, Options{
		MinInterval:    1 * time.Second,
		PerMinuteLimit: 2,
		PerHourLimit:   3,
		Now:            func() time.Time { return now },
		Sleep:          func(context.Context, time.Duration) error { return nil },
		Jitter:         func(time.Duration) time.Duration { return 0 },
	})

	for i := 0; i < 2; i++ {
		if _, err := guard.Get(context.Background(), fetch.Request{SourceID: "javdb", URL: "https://javdb.test"}); err != nil {
			t.Fatalf("call %d failed: %v", i, err)
		}
		now = now.Add(5 * time.Second)
	}
	_, err := guard.Get(context.Background(), fetch.Request{SourceID: "javdb", URL: "https://javdb.test"})
	var gErr *GuardError
	if !errors.As(err, &gErr) || gErr.Kind != KindQuota {
		t.Fatalf("expected minute quota error, got %v", err)
	}

	now = now.Add(2 * time.Minute)
	if _, err := guard.Get(context.Background(), fetch.Request{SourceID: "javdb", URL: "https://javdb.test"}); err != nil {
		t.Fatalf("call after minute window should succeed: %v", err)
	}
	now = now.Add(2 * time.Minute)
	_, err = guard.Get(context.Background(), fetch.Request{SourceID: "javdb", URL: "https://javdb.test"})
	if !errors.As(err, &gErr) || gErr.Kind != KindQuota {
		t.Fatalf("expected hour quota error, got %v", err)
	}
}

func TestGuardTripsCooldownOn429And403(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	calls := 0
	guard := New(&stubDoer{fn: func(context.Context, fetch.Request) (*fetch.Response, error) {
		calls++
		return &fetch.Response{Status: http.StatusTooManyRequests, Kind: fetch.RateLimited},
			&fetch.Error{Kind: fetch.RateLimited, Status: http.StatusTooManyRequests, Message: "rate limited"}
	}}, Options{
		CooldownDuration: 60 * time.Minute,
		Now:              func() time.Time { return now },
		Sleep:            func(context.Context, time.Duration) error { return nil },
		Jitter:           func(time.Duration) time.Duration { return 0 },
	})

	if _, err := guard.Get(context.Background(), fetch.Request{SourceID: "javdb", URL: "https://javdb.test"}); err == nil {
		t.Fatal("expected 429 error")
	}
	_, err := guard.Get(context.Background(), fetch.Request{SourceID: "javdb", URL: "https://javdb.test"})
	var gErr *GuardError
	if !errors.As(err, &gErr) || gErr.Kind != KindCooldown {
		t.Fatalf("expected cooldown GuardError, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("upstream calls = %d, want 1 during cooldown", calls)
	}
	if st := guard.Status(); st.State != string(KindCooldown) {
		t.Fatalf("status = %#v, want cooldown", st)
	}

	now = now.Add(61 * time.Minute)
	if st := guard.Status(); st.State != "ok" {
		t.Fatalf("status after cooldown expiry = %#v, want ok", st)
	}
}

func TestGuardHardBreakerOnRepeatedAuthFailuresAndBlocked(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	guard := New(&stubDoer{fn: func(context.Context, fetch.Request) (*fetch.Response, error) {
		return &fetch.Response{Status: http.StatusUnauthorized, Kind: fetch.Unauthorized},
			&fetch.Error{Kind: fetch.Unauthorized, Status: http.StatusUnauthorized, Message: "unauthorized"}
	}}, Options{
		Now:    func() time.Time { return now },
		Sleep:  func(context.Context, time.Duration) error { return nil },
		Jitter: func(time.Duration) time.Duration { return 0 },
	})

	_, _ = guard.Do(context.Background(), fetch.Request{SourceID: "javdbapi", URL: "https://api.test/v1/sessions", Purpose: "javdbapi_login"})
	if st := guard.Status(); st.State != "ok" {
		t.Fatalf("single login failure must not trip hard breaker yet: %#v", st)
	}
	_, _ = guard.Do(context.Background(), fetch.Request{SourceID: "javdbapi", URL: "https://api.test/v1/sessions", Purpose: "javdbapi_login"})
	if st := guard.Status(); st.State != string(KindBlocked) {
		t.Fatalf("two login failures should trip hard breaker: %#v", st)
	}
	_, err := guard.Do(context.Background(), fetch.Request{SourceID: "javdb", URL: "https://javdb.test"})
	var gErr *GuardError
	if !errors.As(err, &gErr) || gErr.Kind != KindBlocked {
		t.Fatalf("expected blocked error, got %v", err)
	}

	guard.Reset(true)
	if st := guard.Status(); st.State != "ok" {
		t.Fatalf("status after reset = %#v, want ok", st)
	}

	guard.ReportBlocked("account suspended")
	if st := guard.Status(); st.State != string(KindBlocked) {
		t.Fatalf("ReportBlocked did not trip hard breaker: %#v", st)
	}
}

func TestGuardBoundedLRUCacheAndTTL(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	guard := New(nil, Options{
		CacheMaxEntries:  2,
		CachePositiveTTL: 30 * time.Minute,
		CacheNegativeTTL: 15 * time.Minute,
		Now:              func() time.Time { return now },
	})

	guard.CacheSet("k1", "v1", false)
	guard.CacheSet("k2", nil, true)
	guard.CacheSet("k3", "v3", false) // evicts k1

	if _, hit, _ := guard.CacheGet("k1"); hit {
		t.Fatal("k1 should have been evicted by LRU")
	}
	if _, hit, neg := guard.CacheGet("k2"); !hit || !neg {
		t.Fatalf("k2 negative cache hit=%v neg=%v", hit, neg)
	}

	now = now.Add(16 * time.Minute)
	if _, hit, _ := guard.CacheGet("k2"); hit {
		t.Fatal("negative cache entry should expire after 15m")
	}
	if val, hit, neg := guard.CacheGet("k3"); !hit || neg || val != "v3" {
		t.Fatalf("k3 should still be valid at 16m: val=%v hit=%v neg=%v", val, hit, neg)
	}
	now = now.Add(15 * time.Minute)
	if _, hit, _ := guard.CacheGet("k3"); hit {
		t.Fatal("positive cache entry should expire after 30m")
	}
}

func TestGuardUpdateLimitsClampsUnsafeValues(t *testing.T) {
	guard := New(nil, Options{})
	guard.UpdateLimits(1*time.Second, 500)
	guard.mu.Lock()
	interval := guard.opts.MinInterval
	hourly := guard.opts.PerHourLimit
	guard.mu.Unlock()
	if interval != 3*time.Second || hourly != 120 {
		t.Fatalf("clamped limits = (%s, %d), want (3s, 120)", interval, hourly)
	}
}
