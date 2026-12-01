package sehuatang

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"mgb-light/internal/fetch"
)

type Manifest struct {
	BaseURL string         `json:"base_url"`
	Pages   []ManifestPage `json:"pages"`
}

type ManifestPage struct {
	Role        string `json:"role"`
	File        string `json:"file"`
	RequestURL  string `json:"request_url"`
	Status      int    `json:"status"`
	ContentType string `json:"content_type"`
}

type Fixture struct {
	manifest Manifest
	root     string
	pages    map[string]ManifestPage
	roles    map[string]ManifestPage
}

func LoadFixture(manifestPath string) (*Fixture, error) {
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("read fixture manifest: %w", err)
	}
	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("parse fixture manifest: %w", err)
	}
	if _, err := url.ParseRequestURI(manifest.BaseURL); err != nil {
		return nil, errors.New("fixture base_url is invalid")
	}
	root := filepath.Dir(manifestPath)
	fixture := &Fixture{
		manifest: manifest,
		root:     root,
		pages:    make(map[string]ManifestPage),
		roles:    make(map[string]ManifestPage),
	}
	for _, page := range manifest.Pages {
		if strings.TrimSpace(page.Role) == "" || strings.TrimSpace(page.File) == "" {
			return nil, errors.New("fixture page role and file are required")
		}
		path, err := safeFixturePath(root, page.File)
		if err != nil {
			return nil, err
		}
		if info, err := os.Stat(path); err != nil || info.IsDir() {
			return nil, fmt.Errorf("fixture file for role %s is unavailable", page.Role)
		}
		key, err := fixtureURL(manifest.BaseURL, page.RequestURL)
		if err != nil {
			return nil, fmt.Errorf("fixture request URL for role %s is invalid", page.Role)
		}
		if _, exists := fixture.pages[key]; exists {
			return nil, fmt.Errorf("fixture request URL for role %s is duplicated", page.Role)
		}
		if page.Status == 0 {
			page.Status = http.StatusOK
		}
		fixture.pages[key] = page
		fixture.roles[page.Role] = page
	}
	for _, role := range []string{"list", "detail-magnet", "detail-ed2k", "detail-torrent", "login-expired", "challenge", "attachment-torrent"} {
		if _, ok := fixture.roles[role]; !ok {
			return nil, fmt.Errorf("fixture role %s is missing", role)
		}
	}
	return fixture, nil
}

func safeFixturePath(root, name string) (string, error) {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	path := filepath.Join(rootAbs, filepath.FromSlash(name))
	pathAbs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if pathAbs != rootAbs && !strings.HasPrefix(pathAbs, rootAbs+string(filepath.Separator)) {
		return "", errors.New("fixture file escapes manifest directory")
	}
	return pathAbs, nil
}

func fixtureURL(baseRaw, requestRaw string) (string, error) {
	base, err := url.Parse(baseRaw)
	if err != nil || base.Scheme == "" || base.Host == "" {
		return "", errors.New("fixture base URL is invalid")
	}
	relative, err := url.Parse(requestRaw)
	if err != nil || relative.IsAbs() || relative.Host != "" {
		return "", errors.New("fixture request URL must be relative")
	}
	resolved := base.ResolveReference(relative)
	resolved.Fragment = ""
	return resolved.String(), nil
}

func (f *Fixture) Fetcher() Fetcher {
	return &fixtureFetcher{fixture: f}
}

func (f *Fixture) BaseURL() string { return f.manifest.BaseURL }

func (f *Fixture) RoleURL(role string) (string, error) {
	page, ok := f.roles[role]
	if !ok {
		return "", fmt.Errorf("fixture role %s is missing", role)
	}
	return fixtureURL(f.manifest.BaseURL, page.RequestURL)
}

func (f *Fixture) Page(role string) (ManifestPage, []byte, error) {
	page, ok := f.roles[role]
	if !ok {
		return ManifestPage{}, nil, fmt.Errorf("fixture role %s is missing", role)
	}
	path, err := safeFixturePath(f.root, page.File)
	if err != nil {
		return ManifestPage{}, nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ManifestPage{}, nil, fmt.Errorf("read fixture role %s: %w", role, err)
	}
	return page, data, nil
}

func (f *Fixture) Digest(role string) (string, error) {
	_, data, err := f.Page(role)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

type fixtureFetcher struct {
	fixture *Fixture
}

func (f *fixtureFetcher) Get(_ context.Context, request fetch.Request) (*fetch.Response, error) {
	if f == nil || f.fixture == nil {
		return nil, &fetch.Error{Kind: fetch.NetworkError, Message: "fixture fetcher is unavailable"}
	}
	key, err := fixtureRequestKey(f.fixture.manifest.BaseURL, request.URL)
	if err != nil {
		return nil, &fetch.Error{Kind: fetch.NetworkError, Message: "fixture request URL is invalid"}
	}
	page, ok := f.fixture.pages[key]
	if !ok {
		return nil, &fetch.Error{Kind: fetch.NotFound, Status: http.StatusNotFound, Message: "fixture page not found"}
	}
	path, err := safeFixturePath(f.fixture.root, page.File)
	if err != nil {
		return nil, &fetch.Error{Kind: fetch.NetworkError, Message: "fixture path is invalid"}
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, &fetch.Error{Kind: fetch.NetworkError, Message: "fixture file cannot be read"}
	}
	header := make(http.Header)
	contentType := page.ContentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	header.Set("Content-Type", contentType)
	response := &fetch.Response{
		Status: page.Status, Header: header, Body: body, FinalURL: key,
		Kind: fetch.OK,
	}
	if page.Status == http.StatusOK {
		return response, nil
	}
	switch page.Status {
	case http.StatusUnauthorized:
		response.Kind = fetch.Unauthorized
		return response, &fetch.Error{Kind: fetch.Unauthorized, Status: page.Status, Message: "authentication required"}
	case http.StatusForbidden:
		if fetch.DetectChallenge(mustURL(key), header, body) != "" {
			response.Kind = fetch.Challenge
			return response, &fetch.Error{Kind: fetch.Challenge, Status: page.Status, Message: "challenge page"}
		}
		response.Kind = fetch.Forbidden
		return response, &fetch.Error{Kind: fetch.Forbidden, Status: page.Status, Message: "access forbidden"}
	case http.StatusTooManyRequests:
		response.Kind = fetch.RateLimited
		return response, &fetch.Error{Kind: fetch.RateLimited, Status: page.Status, Message: "rate limited"}
	case http.StatusNotFound:
		response.Kind = fetch.NotFound
		return response, &fetch.Error{Kind: fetch.NotFound, Status: page.Status, Message: "resource not found"}
	default:
		response.Kind = fetch.NetworkError
		return response, &fetch.Error{Kind: fetch.NetworkError, Status: page.Status, Message: "fixture upstream error"}
	}
}

func mustURL(raw string) *url.URL {
	parsed, _ := url.Parse(raw)
	return parsed
}

func fixtureRequestKey(baseRaw, requestRaw string) (string, error) {
	base, err := url.Parse(baseRaw)
	if err != nil || base.Scheme == "" || base.Host == "" {
		return "", errors.New("fixture base URL is invalid")
	}
	request, err := url.Parse(requestRaw)
	if err != nil {
		return "", errors.New("fixture request URL is invalid")
	}
	resolved := base.ResolveReference(request)
	if !strings.EqualFold(resolved.Host, base.Host) {
		return "", errors.New("fixture request host is invalid")
	}
	resolved.Fragment = ""
	return resolved.String(), nil
}
