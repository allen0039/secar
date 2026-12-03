// Package emby synchronizes an Emby movie library into the local catalog and
// accepts library webhooks. It never writes to Emby except through the
// explicitly requested cover repair path.
package emby

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"mgb-light/internal/fetch"
	"mgb-light/internal/match"
)

const SourceID = "emby"

type Fetcher interface {
	Get(context.Context, fetch.Request) (*fetch.Response, error)
}

type Client struct {
	fetcher Fetcher
	baseURL string
	apiKey  string
	userID  string
}

type Item struct {
	ID             string            `json:"Id"`
	Name           string            `json:"Name"`
	Type           string            `json:"Type"`
	Path           string            `json:"Path"`
	ProviderIDs    map[string]string `json:"ProviderIds"`
	ProductionYear int               `json:"ProductionYear"`
	PremiereDate   string            `json:"PremiereDate"`
	DateCreated    string            `json:"DateCreated"`
	Code           string            `json:"-"`
}

type Page struct {
	Items            []Item `json:"Items"`
	TotalRecordCount int    `json:"TotalRecordCount"`
}

type WebhookEvent struct {
	Event string `json:"Event"`
	Item  Item   `json:"Item"`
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

func (c *Client) ItemsPage(ctx context.Context, start, limit int) (*Page, error) {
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
		"Fields":           []string{"Path,ProviderIds,ProductionYear,PremiereDate,DateCreated"},
		"StartIndex":       []string{strconv.Itoa(start)},
		"Limit":            []string{strconv.Itoa(limit)},
		"EnableImages":     []string{"false"},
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
		Headers: map[string]string{
			"Accept":               "application/json",
			"X-Emby-Token":         c.apiKey,
			"X-Emby-Authorization": `MediaBrowser Client="mgb-light", Device="server", DeviceId="mgb-light", Version="1"`,
		},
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
	const pageSize = 500
	var items []Item
	for start := 0; ; start += pageSize {
		page, err := c.ItemsPage(ctx, start, pageSize)
		if err != nil {
			return nil, err
		}
		items = append(items, page.Items...)
		if report != nil {
			report(len(items), page.TotalRecordCount)
		}
		if len(page.Items) == 0 || start+len(page.Items) >= page.TotalRecordCount {
			break
		}
		if maxItems > 0 && len(items) >= maxItems {
			items = items[:maxItems]
			break
		}
	}
	return items, nil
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
	if strings.TrimSpace(event.Event) == "" && event.Item.ID == "" {
		return nil, errors.New("Emby webhook has no event or item")
	}
	event.Item.Code = CodeFromPath(event.Item.Path, event.Item.Name)
	return &event, nil
}
