// Package javdbguard enforces conservative anti-risk-control limits across both
// the JavDB website scraper and mobile App API client. It shares a single
// concurrency lock, adds randomized request pacing, enforces sliding-window
// minute/hour quotas, trips circuit breakers on 429/403/challenge/blocked
// signals, and caches recent results in bounded memory.
package javdbguard

import (
	"container/list"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"mgb-light/internal/fetch"
)

type ErrorKind string

const (
	KindCooldown ErrorKind = "cooldown"
	KindBlocked  ErrorKind = "blocked"
	KindQuota    ErrorKind = "quota"
)

// GuardError is returned when a JavDB request is withheld locally to protect
// the user's account or IP from rate limiting or suspension.
type GuardError struct {
	Kind       ErrorKind
	Message    string
	RetryUntil time.Time
}

func (e *GuardError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

type Doer interface {
	Do(context.Context, fetch.Request) (*fetch.Response, error)
}

type Status struct {
	State         string `json:"state"`
	Reason        string `json:"reason,omitempty"`
	CooldownUntil string `json:"cooldown_until,omitempty"`
	MinuteUsed    int    `json:"minute_used"`
	MinuteLimit   int    `json:"minute_limit"`
	HourUsed      int    `json:"hour_used"`
	HourLimit     int    `json:"hour_limit"`
}

type Options struct {
	MinInterval      time.Duration
	JitterMin        time.Duration
	JitterMax        time.Duration
	PerMinuteLimit   int
	PerHourLimit     int
	CooldownDuration time.Duration
	CacheMaxEntries  int
	CachePositiveTTL time.Duration
	CacheNegativeTTL time.Duration
	Now              func() time.Time
	Sleep            func(context.Context, time.Duration) error
	Jitter           func(time.Duration) time.Duration
}

type cacheEntry struct {
	key       string
	value     any
	negative  bool
	expiresAt time.Time
	elem      *list.Element
}

type Guard struct {
	upstream Doer
	sem      chan struct{}

	mu                      sync.Mutex
	opts                    Options
	lastCall                time.Time
	cooldownUntil           time.Time
	cooldownReason          string
	hardBlocked             bool
	blockedReason           string
	consecutiveAuthFailures int
	timestamps              []time.Time

	cache map[string]*cacheEntry
	lru   *list.List
}

func New(upstream Doer, opts Options) *Guard {
	normalized := normalizeOptions(opts)
	return &Guard{
		upstream: upstream,
		sem:      make(chan struct{}, 1),
		opts:     normalized,
		cache:    make(map[string]*cacheEntry),
		lru:      list.New(),
	}
}

func normalizeOptions(opts Options) Options {
	if opts.MinInterval == 0 {
		opts.MinInterval = 5 * time.Second
	} else if opts.MinInterval > 0 && opts.MinInterval < 3*time.Second && opts.Now == nil {
		// Enforce a conservative 3-second floor in production; tests injecting a
		// clock may pass a small positive duration or override Sleep.
		opts.MinInterval = 3 * time.Second
	}
	if opts.MinInterval > 60*time.Second {
		opts.MinInterval = 60 * time.Second
	}
	if opts.JitterMin < 0 {
		opts.JitterMin = 0
	}
	if opts.JitterMax < opts.JitterMin {
		opts.JitterMax = opts.JitterMin
	}
	if opts.JitterMin == 0 && opts.JitterMax == 0 && opts.Now == nil && opts.Jitter == nil {
		opts.JitterMin = 1500 * time.Millisecond
		opts.JitterMax = 3500 * time.Millisecond
	}
	if opts.PerMinuteLimit <= 0 {
		opts.PerMinuteLimit = 5
	}
	if opts.PerHourLimit <= 0 {
		opts.PerHourLimit = 60
	}
	if opts.PerHourLimit > 120 {
		opts.PerHourLimit = 120
	}
	if opts.CooldownDuration <= 0 {
		opts.CooldownDuration = 60 * time.Minute
	}
	if opts.CacheMaxEntries <= 0 {
		opts.CacheMaxEntries = 64
	}
	if opts.CachePositiveTTL <= 0 {
		opts.CachePositiveTTL = 30 * time.Minute
	}
	if opts.CacheNegativeTTL <= 0 {
		opts.CacheNegativeTTL = 15 * time.Minute
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Sleep == nil {
		opts.Sleep = defaultSleep
	}
	if opts.Jitter == nil {
		opts.Jitter = cryptoJitter
	}
	return opts
}

func defaultSleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func cryptoJitter(max time.Duration) time.Duration {
	if max <= 0 {
		return 0
	}
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return max / 2
	}
	value := binary.BigEndian.Uint64(buf[:])
	return time.Duration(value % uint64(max+1))
}

func (g *Guard) Get(ctx context.Context, req fetch.Request) (*fetch.Response, error) {
	req.Method = http.MethodGet
	return g.Do(ctx, req)
}

func (g *Guard) Do(ctx context.Context, req fetch.Request) (*fetch.Response, error) {
	if g == nil || g.upstream == nil {
		return nil, errors.New("JavDB fetcher is unavailable")
	}
	select {
	case g.sem <- struct{}{}:
		defer func() { <-g.sem }()
	case <-ctx.Done():
		return nil, &fetch.Error{Kind: fetch.NetworkError, Message: "JavDB request canceled while waiting for concurrency slot", Err: ctx.Err()}
	}

	wait, err := g.prepareRequest()
	if err != nil {
		return nil, err
	}
	if wait > 0 {
		if sleepErr := g.opts.Sleep(ctx, wait); sleepErr != nil {
			return nil, &fetch.Error{Kind: fetch.NetworkError, Message: "JavDB request canceled during pacing delay", Err: sleepErr}
		}
	}
	if err := g.markDispatched(); err != nil {
		return nil, err
	}

	resp, doErr := g.upstream.Do(ctx, req)
	g.observeOutcome(req.Purpose, resp, doErr)
	return resp, doErr
}

func (g *Guard) prepareRequest() (time.Duration, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.opts.Now()
	if g.hardBlocked {
		return 0, &GuardError{Kind: KindBlocked, Message: g.blockedReason}
	}
	if !g.cooldownUntil.IsZero() {
		if now.Before(g.cooldownUntil) {
			return 0, &GuardError{
				Kind:       KindCooldown,
				RetryUntil: g.cooldownUntil,
				Message:    fmt.Sprintf("%s（冷却至 %s）", g.cooldownReason, g.cooldownUntil.Local().Format("15:04:05")),
			}
		}
		g.cooldownUntil = time.Time{}
		g.cooldownReason = ""
	}
	g.pruneTimestampsLocked(now)
	minUsed, hourUsed := g.windowCountsLocked(now)
	minLimit := g.minuteLimitLocked()
	if minUsed >= minLimit {
		return 0, &GuardError{
			Kind:    KindQuota,
			Message: fmt.Sprintf("JavDB 已达每分钟风控配额上限（%d/%d 次），请 1 分钟后再试", minUsed, minLimit),
		}
	}
	if hourUsed >= g.opts.PerHourLimit {
		return 0, &GuardError{
			Kind:    KindQuota,
			Message: fmt.Sprintf("JavDB 已达每小时风控配额上限（%d/%d 次），请稍后再试", hourUsed, g.opts.PerHourLimit),
		}
	}
	if g.lastCall.IsZero() {
		return 0, nil
	}
	jitter := g.opts.JitterMin
	if span := g.opts.JitterMax - g.opts.JitterMin; span > 0 {
		jitter += g.opts.Jitter(span)
	}
	nextAllowed := g.lastCall.Add(g.opts.MinInterval + jitter)
	if nextAllowed.After(now) {
		return nextAllowed.Sub(now), nil
	}
	return 0, nil
}

func (g *Guard) markDispatched() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.opts.Now()
	if g.hardBlocked {
		return &GuardError{Kind: KindBlocked, Message: g.blockedReason}
	}
	if !g.cooldownUntil.IsZero() && now.Before(g.cooldownUntil) {
		return &GuardError{
			Kind:       KindCooldown,
			RetryUntil: g.cooldownUntil,
			Message:    fmt.Sprintf("%s（冷却至 %s）", g.cooldownReason, g.cooldownUntil.Local().Format("15:04:05")),
		}
	}
	g.lastCall = now
	g.timestamps = append(g.timestamps, now)
	return nil
}

func (g *Guard) observeOutcome(purpose string, resp *fetch.Response, err error) {
	status := 0
	var kind fetch.Kind
	var retryAfter time.Duration
	if resp != nil {
		status = resp.Status
		kind = resp.Kind
	}
	var fetchErr *fetch.Error
	if errors.As(err, &fetchErr) {
		if fetchErr.Status != 0 {
			status = fetchErr.Status
		}
		if fetchErr.Kind != "" {
			kind = fetchErr.Kind
		}
		if fetchErr.RetryAfter > retryAfter {
			retryAfter = fetchErr.RetryAfter
		}
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.opts.Now()

	switch {
	case status == http.StatusTooManyRequests || kind == fetch.RateLimited:
		cooldown := g.opts.CooldownDuration
		if retryAfter > cooldown {
			cooldown = retryAfter
		}
		g.tripCooldownLocked(now, cooldown, "JavDB 返回请求过于频繁 (HTTP 429)，已自动冷却")
	case status == http.StatusForbidden || kind == fetch.Forbidden || kind == fetch.Challenge || kind == fetch.Blocked:
		reason := "JavDB 触发风控或验证拦截，已自动冷却保护"
		if kind == fetch.Challenge {
			reason = "JavDB 触发验证页拦截，已自动冷却保护"
		}
		g.tripCooldownLocked(now, g.opts.CooldownDuration, reason)
	case (status == http.StatusUnauthorized || kind == fetch.Unauthorized || kind == fetch.LoginRequired) &&
		(purpose == "javdbapi_login" || purpose == "javdb_session_check"):
		g.consecutiveAuthFailures++
		if g.consecutiveAuthFailures >= 2 {
			g.hardBlocked = true
			g.blockedReason = "JavDB 连续登录验证失败，已触发熔断暂停；请检查账号或 Cookie 后手动重置"
		}
	case err == nil && status >= 200 && status < 300 && purpose != "javdbapi_login":
		g.consecutiveAuthFailures = 0
	}
}

func (g *Guard) ReportAuthSuccess() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.consecutiveAuthFailures = 0
	g.mu.Unlock()
}

func (g *Guard) tripCooldownLocked(now time.Time, duration time.Duration, reason string) {
	until := now.Add(duration)
	if until.After(g.cooldownUntil) {
		g.cooldownUntil = until
	}
	g.cooldownReason = reason
}

// ReportBlocked trips the hard circuit breaker when the upstream API explicitly
// marks the account as suspended or blocked.
func (g *Guard) ReportBlocked(reason string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.hardBlocked = true
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "JavDB 接口返回账号受限或封禁提示，已触发熔断停止请求"
	} else {
		reason = "JavDB 账号受限（" + reason + "），已触发熔断停止请求"
	}
	g.blockedReason = reason
}

// ReportAuthFailure counts repeated login failures (for instance when the App
// API returns HTTP 200 with success=0 during /v1/sessions login).
func (g *Guard) ReportAuthFailure(reason string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.consecutiveAuthFailures++
	if g.consecutiveAuthFailures >= 2 {
		g.hardBlocked = true
		if strings.TrimSpace(reason) != "" {
			g.blockedReason = "JavDB 连续登录失败（" + strings.TrimSpace(reason) + "），已触发熔断暂停"
		} else {
			g.blockedReason = "JavDB 连续登录验证失败，已触发熔断暂停；请检查账号或 Cookie 后手动重置"
		}
	}
}

func (g *Guard) UpdateLimits(minInterval time.Duration, hourlyLimit int) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if minInterval > 0 {
		if minInterval < 3*time.Second {
			minInterval = 3 * time.Second
		}
		if minInterval > 60*time.Second {
			minInterval = 60 * time.Second
		}
		g.opts.MinInterval = minInterval
	}
	if hourlyLimit > 0 {
		if hourlyLimit < 10 {
			hourlyLimit = 10
		}
		if hourlyLimit > 120 {
			hourlyLimit = 120
		}
		g.opts.PerHourLimit = hourlyLimit
	}
}

func (g *Guard) Reset(clearBreaker bool) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cache = make(map[string]*cacheEntry)
	g.lru.Init()
	if clearBreaker {
		g.cooldownUntil = time.Time{}
		g.cooldownReason = ""
		g.hardBlocked = false
		g.blockedReason = ""
		g.consecutiveAuthFailures = 0
	}
}

// SetClockForTesting overrides time, sleep, and jitter hooks so integration
// tests can exercise pacing, cooldowns, and quotas deterministically without
// wall-clock delays.
func (g *Guard) SetClockForTesting(now func() time.Time, sleep func(context.Context, time.Duration) error, jitter func(time.Duration) time.Duration) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if now != nil {
		g.opts.Now = now
	}
	if sleep != nil {
		g.opts.Sleep = sleep
	}
	if jitter != nil {
		g.opts.Jitter = jitter
	}
}

func (g *Guard) Status() Status {
	if g == nil {
		return Status{State: "ok", MinuteLimit: 5, HourLimit: 60}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.opts.Now()
	if !g.cooldownUntil.IsZero() && !now.Before(g.cooldownUntil) {
		g.cooldownUntil = time.Time{}
		g.cooldownReason = ""
	}
	g.pruneTimestampsLocked(now)
	minUsed, hourUsed := g.windowCountsLocked(now)
	minLimit := g.minuteLimitLocked()
	status := Status{
		State:       "ok",
		MinuteUsed:  minUsed,
		MinuteLimit: minLimit,
		HourUsed:    hourUsed,
		HourLimit:   g.opts.PerHourLimit,
	}
	switch {
	case g.hardBlocked:
		status.State = string(KindBlocked)
		status.Reason = g.blockedReason
	case !g.cooldownUntil.IsZero() && now.Before(g.cooldownUntil):
		status.State = string(KindCooldown)
		status.Reason = g.cooldownReason
		status.CooldownUntil = g.cooldownUntil.UTC().Format(time.RFC3339)
	case minUsed >= minLimit:
		status.State = string(KindQuota)
		status.Reason = fmt.Sprintf("已达每分钟软配额（%d/%d）", minUsed, minLimit)
	case hourUsed >= g.opts.PerHourLimit:
		status.State = string(KindQuota)
		status.Reason = fmt.Sprintf("已达每小时软配额（%d/%d）", hourUsed, g.opts.PerHourLimit)
	}
	return status
}

func (g *Guard) CacheGet(key string) (any, bool, bool) {
	if g == nil || strings.TrimSpace(key) == "" {
		return nil, false, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	entry, ok := g.cache[key]
	if !ok {
		return nil, false, false
	}
	if g.opts.Now().After(entry.expiresAt) {
		g.removeCacheLocked(entry)
		return nil, false, false
	}
	g.lru.MoveToFront(entry.elem)
	return entry.value, true, entry.negative
}

func (g *Guard) CacheSet(key string, value any, negative bool) {
	if g == nil || strings.TrimSpace(key) == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	ttl := g.opts.CachePositiveTTL
	if negative {
		ttl = g.opts.CacheNegativeTTL
	}
	expiresAt := g.opts.Now().Add(ttl)
	if entry, ok := g.cache[key]; ok {
		entry.value = value
		entry.negative = negative
		entry.expiresAt = expiresAt
		g.lru.MoveToFront(entry.elem)
		return
	}
	entry := &cacheEntry{
		key:       key,
		value:     value,
		negative:  negative,
		expiresAt: expiresAt,
	}
	entry.elem = g.lru.PushFront(entry)
	g.cache[key] = entry
	for g.lru.Len() > g.opts.CacheMaxEntries {
		tail := g.lru.Back()
		if tail == nil {
			break
		}
		g.removeCacheLocked(tail.Value.(*cacheEntry))
	}
}

func (g *Guard) removeCacheLocked(entry *cacheEntry) {
	if entry == nil {
		return
	}
	delete(g.cache, entry.key)
	if entry.elem != nil {
		g.lru.Remove(entry.elem)
	}
}

func (g *Guard) pruneTimestampsLocked(now time.Time) {
	cutoff := now.Add(-time.Hour)
	idx := 0
	for idx < len(g.timestamps) && g.timestamps[idx].Before(cutoff) {
		idx++
	}
	if idx > 0 {
		g.timestamps = append([]time.Time(nil), g.timestamps[idx:]...)
	}
}

func (g *Guard) windowCountsLocked(now time.Time) (int, int) {
	minCutoff := now.Add(-time.Minute)
	minUsed := 0
	for _, ts := range g.timestamps {
		if !ts.Before(minCutoff) {
			minUsed++
		}
	}
	return minUsed, len(g.timestamps)
}

func (g *Guard) minuteLimitLocked() int {
	if g.opts.PerHourLimit > 0 && g.opts.PerHourLimit < g.opts.PerMinuteLimit {
		return g.opts.PerHourLimit
	}
	return g.opts.PerMinuteLimit
}
