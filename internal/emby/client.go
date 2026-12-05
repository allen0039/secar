// Package emby synchronizes an Emby movie library into the local catalog and
// accepts library webhooks. Reads go through the shared Fetcher (so the proxy
// registry applies); the few write/administrative calls use a private direct
// HTTP client so the Fetcher can stay GET-only.
package emby

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"mgb-light/internal/fetch"
	"mgb-light/internal/match"
)

const SourceID = "emby"

// itemFields is the official ItemFields enum subset SECAR needs. LibraryId is
// deliberately absent: it is not part of ItemFields or BaseItemDto, and strict
// Emby servers reject an unknown field name. Library membership is proven with
// the documented ancestors endpoint instead.
const itemFields = "Path,ProviderIds,ProductionYear,PremiereDate,DateCreated,MediaSources,Tags,Genres,ParentId"

type Fetcher interface {
	Get(context.Context, fetch.Request) (*fetch.Response, error)
}

type Client struct {
	fetcher Fetcher
	baseURL string
	apiKey  string
	userID  string
}

type MediaStream struct {
	Type         string `json:"Type"`
	Codec        string `json:"Codec"`
	Language     string `json:"Language"`
	Title        string `json:"Title"`
	DisplayTitle string `json:"DisplayTitle"`
	Width        int    `json:"Width"`
	Height       int    `json:"Height"`
	IsExternal   bool   `json:"IsExternal"`
}

type MediaSource struct {
	ID           string        `json:"Id"`
	Name         string        `json:"Name"`
	Path         string        `json:"Path"`
	Size         int64         `json:"Size"`
	Container    string        `json:"Container"`
	MediaStreams []MediaStream `json:"MediaStreams"`
}

type Item struct {
	ID       string `json:"Id"`
	Name     string `json:"Name"`
	Type     string `json:"Type"`
	Path     string `json:"Path"`
	ParentID string `json:"ParentId"`
	// LibraryID is never decoded from an API or webhook payload. It is filled
	// only from a configured scan scope or a verified ancestors lookup, so a
	// self-reported request field can never admit an item into the catalog.
	LibraryID      string            `json:"-"`
	ProviderIDs    map[string]string `json:"ProviderIds"`
	ProductionYear int               `json:"ProductionYear"`
	PremiereDate   string            `json:"PremiereDate"`
	DateCreated    string            `json:"DateCreated"`
	Tags           []string          `json:"Tags"`
	Genres         []string          `json:"Genres"`
	MediaSources   []MediaSource     `json:"MediaSources"`
	Code           string            `json:"-"`
}

type Page struct {
	Items            []Item `json:"Items"`
	TotalRecordCount int    `json:"TotalRecordCount"`
	// TotalKnown distinguishes a server that reported zero matches from one
	// that omitted TotalRecordCount. A scan without a total cannot prove it saw
	// the whole library, so it must never authorize removals.
	TotalKnown bool `json:"-"`
}

func (p *Page) UnmarshalJSON(data []byte) error {
	var raw struct {
		Items            []Item `json:"Items"`
		TotalRecordCount *int   `json:"TotalRecordCount"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	p.Items = raw.Items
	if raw.TotalRecordCount != nil {
		p.TotalRecordCount = *raw.TotalRecordCount
		p.TotalKnown = true
	}
	return nil
}

// Library is one Emby view / media folder the operator can choose to monitor.
type Library struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	CollectionType string   `json:"collection_type,omitempty"`
	Locations      []string `json:"locations,omitempty"`
}

// ServerInfo is the stable subset of /System/Info the console displays.
type ServerInfo struct {
	ID         string `json:"id,omitempty"`
	ServerName string `json:"server_name"`
	Version    string `json:"version"`
}

type WebhookEvent struct {
	Event            string     `json:"Event"`
	NotificationType string     `json:"NotificationType"`
	Item             Item       `json:"Item"`
	Library          Library    `json:"Library"`
	Server           ServerInfo `json:"Server"`
}

// Kind folds Emby's own event names and the plugin field names used by common
// notification integrations into one small vocabulary.
func (e *WebhookEvent) Kind() string {
	if e == nil {
		return ""
	}
	raw := strings.ToLower(strings.TrimSpace(firstNonEmpty(e.Event, e.NotificationType)))
	switch raw {
	case "library.new", "item.added", "library.added", "itemadded", "libraryadded":
		return "added"
	case "library.deleted", "item.removed", "library.removed", "item.deleted",
		"itemremoved", "librarydeleted", "itemdeleted":
		return "removed"
	case "item.updated", "library.updated", "itemupdated", "libraryupdated":
		return "updated"
	}
	if strings.HasPrefix(raw, "playback") {
		return "playback"
	}
	return raw
}

func (e *WebhookEvent) IsDeletion() bool { return e.Kind() == "removed" }

func (e *WebhookEvent) IsAddition() bool {
	kind := e.Kind()
	return kind == "added" || kind == "updated"
}

func New(fetcher Fetcher, baseURL, apiKey, userID string) *Client {
	return &Client{
		fetcher: fetcher,
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		apiKey:  strings.TrimSpace(apiKey),
		userID:  strings.TrimSpace(userID),
	}
}

func (c *Client) Configured() bool {
	return c != nil && c.fetcher != nil && c.baseURL != "" && c.apiKey != ""
}

func (c *Client) headers() map[string]string {
	return map[string]string{
		"Accept":               "application/json",
		"X-Emby-Token":         c.apiKey,
		"X-Emby-Authorization": `MediaBrowser Client="mgb-light", Device="server", DeviceId="mgb-light", Version="1"`,
	}
}

// ItemsPage reads one page of movie items. The optional parentID scopes the
// query to a single Emby library/view.
func (c *Client) ItemsPage(ctx context.Context, start, limit int, parentID ...string) (*Page, error) {
	if !c.Configured() {
		return nil, errors.New("Emby URL and API key must be configured")
	}
	if start < 0 {
		start = 0
	}
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	query := url.Values{
		"Recursive":        []string{"true"},
		"IncludeItemTypes": []string{"Movie"},
		"Fields":           []string{itemFields},
		"StartIndex":       []string{strconv.Itoa(start)},
		"Limit":            []string{strconv.Itoa(limit)},
		"EnableImages":     []string{"false"},
	}
	if len(parentID) > 0 {
		if parent := strings.TrimSpace(parentID[0]); parent != "" {
			query.Set("ParentId", parent)
		}
	}
	if c.userID != "" {
		query.Set("UserId", c.userID)
	}
	target := c.baseURL + "/Items?" + query.Encode()
	response, err := c.fetcher.Get(ctx, fetch.Request{
		SourceID: SourceID, URL: target, Purpose: "emby_library",
		// Library pages are dynamic and authenticated; caching them would pin
		// stale inventory and an API key derived header combination.
		NoCache: true,
		Headers: c.headers(),
	})
	if err != nil {
		return nil, err
	}
	if response == nil {
		return nil, &fetch.Error{Kind: fetch.ParseError, Message: "empty Emby response"}
	}
	if response.Kind != "" && response.Kind != fetch.OK {
		return nil, &fetch.Error{Kind: response.Kind, Status: response.Status, Message: "Emby rejected the request"}
	}
	if response.Status != http.StatusOK {
		return nil, &fetch.Error{Kind: fetch.ParseError, Status: response.Status, Message: "unexpected Emby status"}
	}
	var page Page
	if err := json.Unmarshal(response.Body, &page); err != nil {
		return nil, &fetch.Error{Kind: fetch.ParseError, Message: "invalid Emby JSON"}
	}
	for index := range page.Items {
		page.Items[index].Code = CodeFromPath(page.Items[index].Path, page.Items[index].Name)
	}
	return &page, nil
}

func (c *Client) Scan(ctx context.Context, maxItems int) ([]Item, error) {
	return c.ScanWithProgress(ctx, maxItems, nil)
}

func (c *Client) ScanWithProgress(ctx context.Context, maxItems int, report func(int, int)) ([]Item, error) {
	return c.ScanLibraryWithProgress(ctx, "", maxItems, report)
}

// ScanLibraryWithProgress scans one library (or the whole library when
// libraryID is empty) and reports progress against the Emby total. It keeps
// the historical slice-returning contract; reconciliation uses the streaming
// variant below so it never holds the whole library in memory.
func (c *Client) ScanLibraryWithProgress(ctx context.Context, libraryID string, maxItems int, report func(int, int)) ([]Item, error) {
	var items []Item
	err := c.ScanLibraryStream(ctx, libraryID, maxItems, report, func(item Item) error {
		items = append(items, item)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return items, nil
}

// IncompleteScanError reports a library walk that could not prove it saw every
// item (missing or changing total, an empty page before the total was
// covered). Reconciliation must treat the library as unscanned rather than
// assume the remaining items vanished.
type IncompleteScanError struct {
	LibraryID string
	Start     int
	Read      int
	Total     int
	Reason    string
}

func (e *IncompleteScanError) Error() string {
	return fmt.Sprintf("incomplete Emby scan for library %q: %s (start=%d read=%d total=%d)",
		e.LibraryID, e.Reason, e.Start, e.Read, e.Total)
}

// ScanLibraryStream walks the library page by page and hands each item to emit
// as soon as it is parsed. Memory stays bounded by the page size plus a set of
// observed item ids (a few dozen bytes each), which is what proves the walk is
// complete; the full media objects are never retained.
//
// Pagination advances by the number of rows the server actually returned, not
// by the requested page size, so a short intermediate page cannot skip items.
// A missing/changing total, an empty page before the reported total is covered,
// a total that moves backwards, a row without an id, or a duplicate id makes
// the scan fail: those conditions cannot prove the library was fully observed
// and must never authorize removals. A duplicate in particular means the
// server returned fewer unique items than TotalRecordCount, so counting rows
// alone would falsely report completion.
func (c *Client) ScanLibraryStream(ctx context.Context, libraryID string, maxItems int, report func(int, int), emit func(Item) error) error {
	const pageSize = 500
	processed := 0
	start := 0
	expectedTotal := -1
	seen := make(map[string]struct{})
	for {
		page, err := c.ItemsPage(ctx, start, pageSize, libraryID)
		if err != nil {
			return err
		}
		if !page.TotalKnown {
			return &IncompleteScanError{LibraryID: libraryID, Start: start, Read: processed,
				Reason: "server did not report TotalRecordCount"}
		}
		if expectedTotal < 0 {
			expectedTotal = page.TotalRecordCount
		} else if page.TotalRecordCount != expectedTotal {
			return &IncompleteScanError{LibraryID: libraryID, Start: start, Read: processed,
				Total: expectedTotal, Reason: "TotalRecordCount changed during the scan"}
		}
		for index := range page.Items {
			itemID := strings.TrimSpace(page.Items[index].ID)
			if itemID == "" {
				return &IncompleteScanError{LibraryID: libraryID, Start: start, Read: processed,
					Total: expectedTotal, Reason: "item without an id"}
			}
			if _, duplicate := seen[itemID]; duplicate {
				return &IncompleteScanError{LibraryID: libraryID, Start: start, Read: processed,
					Total: expectedTotal, Reason: "duplicate item id " + itemID}
			}
			seen[itemID] = struct{}{}
			if emit != nil {
				if err := emit(page.Items[index]); err != nil {
					return err
				}
			}
			processed++
			if maxItems > 0 && processed >= maxItems {
				return nil
			}
		}
		if report != nil {
			report(processed, expectedTotal)
		}
		next := start + len(page.Items)
		switch {
		case next == expectedTotal:
			return nil
		case next > expectedTotal:
			return &IncompleteScanError{LibraryID: libraryID, Start: start, Read: processed,
				Total: expectedTotal, Reason: "page returned more rows than the reported total"}
		case len(page.Items) == 0:
			return &IncompleteScanError{LibraryID: libraryID, Start: start, Read: processed,
				Total: expectedTotal, Reason: "empty page before the total was covered"}
		}
		start = next
	}
}

// Libraries lists the Emby views (media libraries) an operator can enable.
func (c *Client) Libraries(ctx context.Context) ([]Library, error) {
	if !c.Configured() {
		return nil, errors.New("Emby URL and API key must be configured")
	}
	target := c.baseURL + "/Library/MediaFolders"
	if c.userID != "" {
		target = c.baseURL + "/Users/" + url.PathEscape(c.userID) + "/Views"
	}
	body, err := c.getJSON(ctx, target, "emby_libraries")
	if err != nil {
		return nil, err
	}
	var payload struct {
		Items []struct {
			ID             string   `json:"Id"`
			Name           string   `json:"Name"`
			CollectionType string   `json:"CollectionType"`
			Locations      []string `json:"Locations"`
		} `json:"Items"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, &fetch.Error{Kind: fetch.ParseError, Message: "invalid Emby library JSON"}
	}
	libraries := make([]Library, 0, len(payload.Items))
	for _, item := range payload.Items {
		locations := item.Locations
		if locations == nil {
			locations = []string{}
		}
		libraries = append(libraries, Library{
			ID: item.ID, Name: item.Name,
			CollectionType: item.CollectionType, Locations: locations,
		})
	}
	return libraries, nil
}

// ItemByID fetches a single item with the full monitoring fields. It falls back
// from the user-scoped endpoint to the admin endpoint when Emby rejects it.
func (c *Client) ItemByID(ctx context.Context, itemID string) (*Item, error) {
	itemID = strings.TrimSpace(itemID)
	if itemID == "" {
		return nil, errors.New("Emby item id is required")
	}
	query := url.Values{"Fields": []string{itemFields}}
	var targets []string
	if c.userID != "" {
		targets = append(targets, c.baseURL+"/Users/"+url.PathEscape(c.userID)+"/Items/"+url.PathEscape(itemID)+"?"+query.Encode())
	}
	targets = append(targets, c.baseURL+"/Items/"+url.PathEscape(itemID)+"?"+query.Encode())
	var lastErr error
	for _, target := range targets {
		body, err := c.getJSON(ctx, target, "emby_item")
		if err != nil {
			lastErr = err
			continue
		}
		var item Item
		if err := json.Unmarshal(body, &item); err != nil {
			lastErr = &fetch.Error{Kind: fetch.ParseError, Message: "invalid Emby item JSON"}
			continue
		}
		item.Code = CodeFromPath(item.Path, item.Name)
		return &item, nil
	}
	if lastErr == nil {
		lastErr = errors.New("Emby item lookup failed")
	}
	return nil, lastErr
}

// AncestorIDs returns the ids of a single item's ancestors, including the
// library root. It is the bounded HTTP proof used to verify an inbound
// webhook's library scope: the item payload does not always carry a library id,
// and a callback's own claims are never trusted. Emby documents this as
// GET /Items/{Id}/Ancestors with an optional UserId query; the user-scoped path
// form is not part of the API, so it is never tried.
func (c *Client) AncestorIDs(ctx context.Context, itemID string) ([]string, error) {
	itemID = strings.TrimSpace(itemID)
	if itemID == "" {
		return nil, errors.New("Emby item id is required")
	}
	if !c.Configured() {
		return nil, errors.New("Emby URL and API key must be configured")
	}
	query := url.Values{}
	if c.userID != "" {
		query.Set("UserId", c.userID)
	}
	target := c.baseURL + "/Items/" + url.PathEscape(itemID) + "/Ancestors"
	if encoded := query.Encode(); encoded != "" {
		target += "?" + encoded
	}
	body, err := c.getJSON(ctx, target, "emby_ancestors")
	if err != nil {
		return nil, err
	}
	return decodeEmbyIDs(body)
}

func decodeEmbyIDs(body []byte) ([]string, error) {
	var direct []struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal(body, &direct); err == nil {
		ids := make([]string, 0, len(direct))
		for _, item := range direct {
			if id := strings.TrimSpace(item.ID); id != "" {
				ids = append(ids, id)
			}
		}
		return ids, nil
	}
	var wrapped struct {
		Items []struct {
			ID string `json:"Id"`
		} `json:"Items"`
	}
	if err := json.Unmarshal(body, &wrapped); err != nil {
		return nil, &fetch.Error{Kind: fetch.ParseError, Message: "invalid Emby ancestors JSON"}
	}
	ids := make([]string, 0, len(wrapped.Items))
	for _, item := range wrapped.Items {
		if id := strings.TrimSpace(item.ID); id != "" {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// TestConnection verifies the configured URL and API key through /System/Info.
func (c *Client) TestConnection(ctx context.Context) (*ServerInfo, error) {
	if !c.Configured() {
		return nil, errors.New("Emby URL and API key must be configured")
	}
	body, err := c.getJSON(ctx, c.baseURL+"/System/Info", "emby_system_info")
	if err != nil {
		return nil, err
	}
	var payload struct {
		ID         string `json:"Id"`
		ServerName string `json:"ServerName"`
		Version    string `json:"Version"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, &fetch.Error{Kind: fetch.ParseError, Message: "invalid Emby system info JSON"}
	}
	return &ServerInfo{ID: payload.ID, ServerName: payload.ServerName, Version: payload.Version}, nil
}

func (c *Client) getJSON(ctx context.Context, target, purpose string) ([]byte, error) {
	response, err := c.fetcher.Get(ctx, fetch.Request{
		SourceID: SourceID, URL: target, Purpose: purpose,
		NoCache: true, Headers: c.headers(),
	})
	if err != nil {
		return nil, err
	}
	if response == nil {
		return nil, &fetch.Error{Kind: fetch.ParseError, Message: "empty Emby response"}
	}
	if response.Kind != "" && response.Kind != fetch.OK {
		return nil, &fetch.Error{Kind: response.Kind, Status: response.Status, Message: "Emby rejected the request"}
	}
	if response.Status != http.StatusOK {
		return nil, &fetch.Error{Kind: fetch.ParseError, Status: response.Status, Message: "unexpected Emby status"}
	}
	return response.Body, nil
}

// DeleteItem removes one item from Emby. It uses a private direct transport so
// the shared Fetcher stays GET-only and never inherits a mutating method.
func (c *Client) DeleteItem(ctx context.Context, itemID string) error {
	itemID = strings.TrimSpace(itemID)
	if itemID == "" {
		return errors.New("Emby item id is required")
	}
	if c.baseURL == "" || c.apiKey == "" {
		return errors.New("Emby URL and API key must be configured")
	}
	response, err := c.doDirect(ctx, http.MethodDelete, c.baseURL+"/Items/"+url.PathEscape(itemID))
	if err != nil {
		return err
	}
	defer response.Body.Close()
	// 404 means the item is already gone; deletion is idempotent.
	if response.StatusCode == http.StatusNotFound {
		return nil
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return &Error{Status: response.StatusCode, Message: "Emby rejected the delete request"}
	}
	return nil
}

// RefreshLibrary asks Emby to rescan its media libraries.
func (c *Client) RefreshLibrary(ctx context.Context) error {
	if c.baseURL == "" || c.apiKey == "" {
		return errors.New("Emby URL and API key must be configured")
	}
	response, err := c.doDirect(ctx, http.MethodPost, c.baseURL+"/Library/Refresh")
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return &Error{Status: response.StatusCode, Message: "Emby rejected the library refresh"}
	}
	return nil
}

// Error is returned by the direct (mutating) Emby calls.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string {
	if e.Status > 0 {
		return fmt.Sprintf("%s (status %d)", e.Message, e.Status)
	}
	return e.Message
}

func (c *Client) doDirect(ctx context.Context, method, target string) (*http.Response, error) {
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		IdleConnTimeout:       60 * time.Second,
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   30 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	request, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return nil, &Error{Message: "Emby request construction failed"}
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("X-Emby-Token", c.apiKey)
	request.Header.Set("X-Emby-Authorization", `MediaBrowser Client="mgb-light", Device="server", DeviceId="mgb-light", Version="1"`)
	response, err := client.Do(request)
	if err != nil {
		return nil, &Error{Message: "Emby network error"}
	}
	return response, nil
}

func CodeFromPath(path, name string) string {
	candidates := []string{}
	base := filepath.Base(strings.TrimSpace(path))
	if base != "" && base != "." {
		if ext := filepath.Ext(base); ext != "" {
			base = strings.TrimSuffix(base, ext)
		}
		candidates = append(candidates, base)
	}
	if strings.TrimSpace(name) != "" {
		candidates = append(candidates, name)
	}
	for _, candidate := range candidates {
		codes := match.ExtractCodes(candidate)
		if len(codes) > 0 {
			return match.NormalizeCode(codes[0])
		}
	}
	return ""
}

func DecodeWebhook(body []byte) (*WebhookEvent, error) {
	if len(body) == 0 {
		return nil, errors.New("Emby webhook body is empty")
	}
	var event WebhookEvent
	if err := json.Unmarshal(body, &event); err != nil {
		return nil, fmt.Errorf("invalid Emby webhook: %w", err)
	}
	if strings.TrimSpace(event.Event) == "" && strings.TrimSpace(event.NotificationType) == "" && event.Item.ID == "" {
		return nil, errors.New("Emby webhook has no event or item")
	}
	event.Item.Code = CodeFromPath(event.Item.Path, event.Item.Name)
	// Library.Id is the callback's self-reported library; it is intentionally
	// kept separate from Item.LibraryID, which only reflects an actual library
	// field in the item payload. The app verifies the claim before any effect.
	return &event, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
