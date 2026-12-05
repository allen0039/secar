package proxy

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mgb-light/internal/config"
	"mgb-light/internal/store"

	"golang.org/x/net/http/httpproxy"
	xproxy "golang.org/x/net/proxy"
)

const (
	ModeInherit = "inherit"
	ModeDirect  = "direct"
	ModeCustom  = "custom"

	DBProxyKey = "proxy.runtime"
)

var (
	ErrLocked        = errors.New("proxy settings are locked by MGB_PROXY_LOCK")
	ErrInvalidConfig = errors.New("invalid proxy configuration")
	ErrProbeFailed   = errors.New("proxy probe failed")
	urlCredentials   = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^\s/?#]*@`)
)

type probeFailure struct {
	cause error
}

func (e *probeFailure) Error() string { return ErrProbeFailed.Error() }
func (e *probeFailure) Unwrap() error { return e.cause }
func (e *probeFailure) Is(target error) bool {
	return target == ErrProbeFailed
}

type SourceSettings struct {
	Mode string `json:"mode"`
	URL  string `json:"url,omitempty"`
}

type Settings struct {
	Enabled        bool                      `json:"enabled"`
	URL            string                    `json:"url"`
	NoProxy        []string                  `json:"no_proxy"`
	ConnectTimeout time.Duration             `json:"connect_timeout_ns"`
	RequestTimeout time.Duration             `json:"request_timeout_ns"`
	Sources        map[string]SourceSettings `json:"sources"`
}

type SourceInfo struct {
	Mode              string `json:"mode"`
	URL               string `json:"url"`
	CredentialPresent bool   `json:"credential_present"`
}

type Snapshot struct {
	Revision       uint64    `json:"revision"`
	Settings       Settings  `json:"settings"`
	Origin         string    `json:"origin"`
	CreatedAt      time.Time `json:"created_at"`
	transports     map[string]*http.Transport
	transportsInfo map[string]SourceInfo
}

func (s *Snapshot) TransportFor(sourceID string) (*http.Transport, string, error) {
	if s == nil {
		return nil, "", errors.New("proxy snapshot is not initialized")
	}
	transport, ok := s.transports[sourceID]
	if !ok {
		return nil, "", fmt.Errorf("no transport configured for source %s", sourceID)
	}
	return transport, s.transportsInfo[sourceID].Mode, nil
}

// CloseIdleConnections releases the idle pool of every transport a probe
// snapshot created, so a one-off connectivity check does not hold sockets open.
func (s *Snapshot) CloseIdleConnections() {
	if s == nil {
		return
	}
	for _, transport := range s.transports {
		transport.CloseIdleConnections()
	}
}

type Registry struct {
	current atomic.Pointer[Snapshot]
	buildMu sync.Mutex
}

func NewRegistry(settings Settings, origin string) (*Registry, error) {
	registry := &Registry{}
	snapshot, err := registry.Build(settings, origin)
	if err != nil {
		return nil, err
	}
	registry.current.Store(snapshot)
	return registry, nil
}

func (r *Registry) Current() *Snapshot { return r.current.Load() }

func (r *Registry) TransportFor(sourceID string) (*http.Transport, string, error) {
	snapshot := r.current.Load()
	if snapshot == nil {
		return nil, "", errors.New("proxy registry is not initialized")
	}
	return snapshot.TransportFor(sourceID)
}

func (r *Registry) InfoFor(sourceID string) SourceInfo {
	snapshot := r.current.Load()
	if snapshot == nil {
		return SourceInfo{}
	}
	return snapshot.transportsInfo[sourceID]
}

func (r *Registry) RequestTimeout() time.Duration {
	snapshot := r.current.Load()
	if snapshot == nil {
		return 0
	}
	return snapshot.Settings.RequestTimeout
}

// Build constructs an unpublished snapshot. Building before persistence ensures
// a malformed proxy URL can never replace a working runtime configuration.
func (r *Registry) Build(settings Settings, origin string) (*Snapshot, error) {
	r.buildMu.Lock()
	defer r.buildMu.Unlock()
	if err := ValidateSettings(settings); err != nil {
		return nil, err
	}
	snapshot := &Snapshot{
		Settings:       cloneSettings(settings),
		Origin:         origin,
		CreatedAt:      time.Now().UTC(),
		transports:     make(map[string]*http.Transport),
		transportsInfo: make(map[string]SourceInfo),
	}
	if current := r.current.Load(); current != nil {
		snapshot.Revision = current.Revision + 1
	} else {
		snapshot.Revision = 1
	}

	names := make(map[string]struct{})
	for name := range settings.Sources {
		names[name] = struct{}{}
	}
	for _, name := range knownSourceNames {
		names[name] = struct{}{}
	}
	for name := range names {
		source := settings.Sources[name]
		if source.Mode == "" {
			if name == "qbittorrent" || name == "clouddrive2" {
				source.Mode = ModeDirect
			} else {
				source.Mode = ModeInherit
			}
		}
		proxyURL := ""
		switch source.Mode {
		case ModeInherit:
			if settings.Enabled {
				proxyURL = settings.URL
			}
		case ModeDirect:
			proxyURL = ""
		case ModeCustom:
			proxyURL = source.URL
		default:
			return nil, fmt.Errorf("%w: unsupported mode for %s", ErrInvalidConfig, name)
		}
		transport, err := buildTransport(proxyURL, settings.NoProxy, settings.ConnectTimeout)
		if err != nil {
			return nil, fmt.Errorf("%w: %s", err, name)
		}
		snapshot.transports[name] = transport
		// Persist the materialised default so the next load (and the settings
		// UI) sees every known source instead of silently missing ones.
		snapshot.Settings.Sources[name] = source
		snapshot.transportsInfo[name] = SourceInfo{
			Mode:              source.Mode,
			URL:               RedactURL(proxyURL),
			CredentialPresent: CredentialPresent(proxyURL),
		}
	}
	return snapshot, nil
}

// knownSourceNames lists every source the application can route. Older
// persisted proxy.runtime documents predate javdbapi/emby/cover/telegram, so a
// snapshot built only from the stored map left those sources without a
// transport and requests failed with "source is not configured". Building the
// full set here (and persisting it) makes old documents forward compatible.
var knownSourceNames = []string{
	"avfan", "sehuatang", "agaghhh", "javdb", "javdbapi", "emby", "cover", "telegram",
	"qbittorrent", "clouddrive2",
}

func (r *Registry) Publish(snapshot *Snapshot) {
	old := r.current.Swap(snapshot)
	if old != nil {
		for _, transport := range old.transports {
			transport.CloseIdleConnections()
		}
	}
}

func (r *Registry) Apply(settings Settings, origin string) (*Snapshot, error) {
	snapshot, err := r.Build(settings, origin)
	if err != nil {
		return nil, err
	}
	r.Publish(snapshot)
	return snapshot, nil
}

func buildTransport(rawProxy string, noProxy []string, connectTimeout time.Duration) (*http.Transport, error) {
	if connectTimeout <= 0 {
		connectTimeout = 10 * time.Second
	}
	dialer := &net.Dialer{
		Timeout:   connectTimeout,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
	}
	if rawProxy == "" {
		return transport, nil
	}
	parsed, err := url.Parse(rawProxy)
	if err != nil {
		return nil, fmt.Errorf("%w: proxy URL could not be parsed", ErrInvalidConfig)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
		noProxyFn := noProxyFunc(rawProxy, noProxy)
		transport.Proxy = func(req *http.Request) (*url.URL, error) {
			bypass, err := noProxyFn(req.URL)
			if err != nil {
				return nil, err
			}
			if bypass {
				return nil, nil
			}
			return parsed, nil
		}
	case "socks5", "socks5h":
		var auth *xproxy.Auth
		if parsed.User != nil {
			username := parsed.User.Username()
			proxyPass, _ := parsed.User.Password()
			auth = &xproxy.Auth{User: username, Password: proxyPass}
		}
		socksDialer, err := xproxy.SOCKS5("tcp", parsed.Host, auth, dialer)
		if err != nil {
			return nil, fmt.Errorf("%w: SOCKS5 dialer initialization failed", ErrInvalidConfig)
		}
		noProxyFn := noProxyFunc("socks5://"+parsed.Host, noProxy)
		remoteDNS := strings.EqualFold(parsed.Scheme, "socks5h")
		transport.Proxy = nil
		transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			targetURL := &url.URL{Scheme: "http", Host: net.JoinHostPort(host, port)}
			bypass, err := noProxyFn(targetURL)
			if err != nil {
				return nil, err
			}
			if bypass {
				return dialer.DialContext(ctx, network, address)
			}
			dialAddress := address
			if !remoteDNS && net.ParseIP(host) == nil {
				ips, err := net.DefaultResolver.LookupHost(ctx, host)
				if err != nil {
					return nil, fmt.Errorf("resolve SOCKS5 target: %w", err)
				}
				if len(ips) == 0 {
					return nil, errors.New("resolve SOCKS5 target: no address")
				}
				dialAddress = net.JoinHostPort(ips[0], port)
			}
			type contextDialer interface {
				DialContext(context.Context, string, string) (net.Conn, error)
			}
			if cd, ok := socksDialer.(contextDialer); ok {
				return cd.DialContext(ctx, network, dialAddress)
			}
			return socksDialer.Dial(network, dialAddress)
		}
	default:
		return nil, fmt.Errorf("%w: unsupported proxy scheme", ErrInvalidConfig)
	}
	return transport, nil
}

func noProxyFunc(rawProxy string, noProxy []string) func(*url.URL) (bool, error) {
	cfg := &httpproxy.Config{
		HTTPProxy:  rawProxy,
		HTTPSProxy: rawProxy,
		NoProxy:    strings.Join(noProxy, ","),
	}
	proxyForURL := cfg.ProxyFunc()
	return func(target *url.URL) (bool, error) {
		if target == nil {
			return false, errors.New("no_proxy evaluation failed: target URL is missing")
		}
		proxied, err := proxyForURL(target)
		if err != nil {
			return false, errors.New("no_proxy evaluation failed")
		}
		return proxied == nil, nil
	}
}

// ShouldProxyURL reports whether a request to targetURL would actually leave
// through rawProxy, i.e. the proxy is set and no_proxy does not bypass it.
// Connectivity probes use it to distinguish "the flag is on" from "this host
// really travels through the proxy".
func ShouldProxyURL(rawProxy string, noProxy []string, targetURL string) (bool, error) {
	if strings.TrimSpace(rawProxy) == "" {
		return false, nil
	}
	target, err := url.Parse(targetURL)
	if err != nil || target.Host == "" {
		return false, errors.New("no_proxy evaluation failed: target URL is invalid")
	}
	bypass, err := noProxyFunc(rawProxy, noProxy)(target)
	if err != nil {
		return false, err
	}
	return !bypass, nil
}

// BuildProbeTransport exposes the transport builder for one-off probes that need
// a route the registry does not hold (the global baseline target).
func BuildProbeTransport(rawProxy string, noProxy []string, connectTimeout time.Duration) (*http.Transport, error) {
	return buildTransport(rawProxy, noProxy, connectTimeout)
}

func ValidateSettings(settings Settings) error {
	if settings.ConnectTimeout <= 0 || settings.RequestTimeout <= 0 {
		return fmt.Errorf("%w: timeouts must be positive", ErrInvalidConfig)
	}
	if settings.Enabled && settings.URL != "" {
		if err := validateProxyURL(settings.URL); err != nil {
			return err
		}
	}
	for name, source := range settings.Sources {
		switch source.Mode {
		case "", ModeInherit, ModeDirect:
		case ModeCustom:
			if source.URL == "" {
				return fmt.Errorf("%w: custom mode for %s requires a URL", ErrInvalidConfig, name)
			}
			if err := validateProxyURL(source.URL); err != nil {
				return fmt.Errorf("%w: invalid custom URL for %s", ErrInvalidConfig, name)
			}
		default:
			return fmt.Errorf("%w: unsupported mode for %s", ErrInvalidConfig, name)
		}
	}
	return nil
}

func validateProxyURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("%w: proxy URL must include host and port", ErrInvalidConfig)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return fmt.Errorf("%w: unsupported proxy scheme", ErrInvalidConfig)
	}
	if _, _, err := net.SplitHostPort(parsed.Host); err != nil {
		return fmt.Errorf("%w: proxy URL must include a valid port", ErrInvalidConfig)
	}
	return nil
}

func RedactURL(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

func CredentialPresent(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && parsed.User != nil
}

func RedactText(text string) string {
	text = urlCredentials.ReplaceAllString(text, "$1[REDACTED]@")
	return text
}

func MergeProxyURL(newRaw, oldRaw string) string {
	newURL, err := url.Parse(strings.TrimSpace(newRaw))
	if err != nil || newURL.Host == "" {
		return strings.TrimSpace(newRaw)
	}
	oldURL, err := url.Parse(strings.TrimSpace(oldRaw))
	if err != nil || oldURL.User == nil {
		return newURL.String()
	}
	if newURL.User == nil {
		if strings.EqualFold(newURL.Scheme, oldURL.Scheme) && strings.EqualFold(newURL.Host, oldURL.Host) {
			newURL.User = oldURL.User
		}
		return newURL.String()
	}
	username := newURL.User.Username()
	proxyPass, _ := newURL.User.Password()
	if username == oldURL.User.Username() && proxyPass == "" {
		if oldPassword, ok := oldURL.User.Password(); ok {
			newURL.User = url.UserPassword(username, oldPassword)
		}
	}
	return newURL.String()
}

func Bootstrap(cfg config.Config) Settings {
	sources := make(map[string]SourceSettings)
	modeDefaults := func(name string) string {
		if name == "qbittorrent" || name == "clouddrive2" {
			return ModeDirect
		}
		return ModeInherit
	}
	for name, source := range cfg.Sources {
		mode := source.Proxy
		if mode == "" {
			mode = modeDefaults(name)
		}
		sources[name] = SourceSettings{Mode: mode, URL: source.ProxyURL}
	}
	for name, source := range cfg.Delivery {
		mode := source.Proxy
		if mode == "" {
			mode = ModeDirect
		}
		sources[name] = SourceSettings{Mode: mode, URL: source.ProxyURL}
	}
	return Settings{
		Enabled:        cfg.Proxy.Enabled,
		URL:            cfg.Proxy.DefaultURL,
		NoProxy:        append([]string(nil), cfg.Proxy.NoProxy...),
		ConnectTimeout: cfg.Proxy.ConnectTimeout.Duration(),
		RequestTimeout: cfg.Proxy.RequestTimeout.Duration(),
		Sources:        sources,
	}
}

func cloneSettings(settings Settings) Settings {
	out := settings
	out.NoProxy = append([]string(nil), settings.NoProxy...)
	out.Sources = make(map[string]SourceSettings, len(settings.Sources))
	for name, source := range settings.Sources {
		out.Sources[name] = source
	}
	return out
}

type SettingStore interface {
	LoadSetting(ctx context.Context, key string) ([]byte, bool, error)
	SaveSetting(ctx context.Context, key string, value []byte, isSecret bool) error
	DeleteSetting(ctx context.Context, key string) error
}

type Manager struct {
	mu              sync.Mutex
	store           SettingStore
	registry        *Registry
	bootstrap       Settings
	origin          string
	bootstrapOrigin string
	locked          bool
	loadError       atomic.Pointer[error]
}

func NewManager(ctx context.Context, settingStore SettingStore, cfg config.Config) (*Manager, error) {
	bootstrap := Bootstrap(cfg)
	registry, err := NewRegistry(bootstrap, cfg.Proxy.Source)
	if err != nil {
		return nil, err
	}
	manager := &Manager{
		store:           settingStore,
		registry:        registry,
		bootstrap:       bootstrap,
		origin:          cfg.Proxy.Source,
		bootstrapOrigin: cfg.Proxy.Source,
		locked:          cfg.Proxy.Lock,
	}
	if cfg.Proxy.Lock {
		return manager, nil
	}
	data, _, err := settingStore.LoadSetting(ctx, DBProxyKey)
	if errors.Is(err, store.ErrNotFound) || isSettingsTableMissing(err) {
		return manager, nil
	}
	if err != nil {
		manager.setLoadError(err)
		return manager, nil
	}
	var settings Settings
	if err := json.Unmarshal(data, &settings); err != nil {
		manager.setLoadError(errors.New("database proxy settings are corrupt; bootstrap configuration is active"))
		return manager, nil
	}
	snapshot, err := registry.Apply(settings, "database")
	if err != nil {
		manager.setLoadError(errors.New("database proxy settings failed validation; bootstrap configuration is active"))
		return manager, nil
	}
	manager.origin = snapshot.Origin
	return manager, nil
}

func (m *Manager) Registry() *Registry { return m.registry }

func (m *Manager) Locked() bool { return m.locked }

func (m *Manager) LoadError() error {
	if value := m.loadError.Load(); value != nil {
		return *value
	}
	return nil
}

func (m *Manager) setLoadError(err error) {
	if err == nil {
		m.loadError.Store(nil)
		return
	}
	m.loadError.Store(&err)
}

func (m *Manager) Origin() string {
	snapshot := m.registry.Current()
	if snapshot == nil {
		return m.origin
	}
	return snapshot.Origin
}

func (m *Manager) Settings() Settings {
	snapshot := m.registry.Current()
	if snapshot == nil {
		return cloneSettings(m.bootstrap)
	}
	return cloneSettings(snapshot.Settings)
}

func (m *Manager) Save(ctx context.Context, next Settings, testBeforeApply bool, probe func(context.Context, Settings) error) (*Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.locked {
		return nil, ErrLocked
	}
	next = normalizeSettings(next)
	candidate, err := m.registry.Build(next, "database")
	if err != nil {
		return nil, err
	}
	if testBeforeApply {
		if probe == nil {
			return nil, errors.New("proxy probe is unavailable")
		}
		if err := probe(ctx, next); err != nil {
			return nil, &probeFailure{cause: err}
		}
	}
	encoded, err := json.Marshal(next)
	if err != nil {
		return nil, errors.New("encode proxy settings")
	}
	if err := m.store.SaveSetting(ctx, DBProxyKey, encoded, true); err != nil {
		return nil, err
	}
	m.registry.Publish(candidate)
	m.setLoadError(nil)
	return candidate, nil
}

func (m *Manager) Reset(ctx context.Context) (*Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.store.DeleteSetting(ctx, DBProxyKey); err != nil {
		return nil, err
	}
	snapshot, err := m.registry.Apply(m.bootstrap, m.bootstrapOrigin)
	if err != nil {
		return nil, err
	}
	m.setLoadError(nil)
	return snapshot, nil
}

func isSettingsTableMissing(err error) bool {
	return store.IsMissingRelation(err)
}

func normalizeSettings(settings Settings) Settings {
	for name, source := range settings.Sources {
		switch source.Mode {
		case ModeInherit, ModeDirect, ModeCustom:
		default:
			if name == "qbittorrent" || name == "clouddrive2" {
				source.Mode = ModeDirect
			} else {
				source.Mode = ModeInherit
			}
		}
		settings.Sources[name] = source
	}
	return settings
}
