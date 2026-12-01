package agaghhh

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

const SourceID = "agaghhh"

var requiredRoles = []string{
	"bt-list",
	"bt-detail",
	"subtitle-list",
	"subtitle-detail",
	"login-expired",
	"challenge",
}

type Fetcher interface {
	Get(ctx context.Context, request fetch.Request) (*fetch.Response, error)
}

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
	return loadFixture(manifestPath, requiredRoles)
}

// LoadFixtureFor validates the complete manifest and only requires the roles
// requested by the caller. Gate0 deliberately keeps using LoadFixture so its
// six-role B2-Lite contract remains strict while incremental adapters can load
// the fixtures they are allowed to implement.
func LoadFixtureFor(manifestPath string, roles ...string) (*Fixture, error) {
	required := make([]string, 0, len(roles))
	seen := make(map[string]bool, len(roles))
	for _, role := range roles {
		role = strings.TrimSpace(role)
		if role == "" {
			return nil, errors.New("fixture roles must be non-empty")
		}
		if seen[role] {
			return nil, fmt.Errorf("fixture role %s is requested more than once", role)
		}
		seen[role] = true
		required = append(required, role)
	}
	if len(required) == 0 {
		return nil, errors.New("at least one fixture role is required")
	}
	return loadFixture(manifestPath, required)
}

func loadFixture(manifestPath string, required []string) (*Fixture, error) {
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("read fixture manifest: %w", err)
	}
	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("parse fixture manifest: %w", err)
	}
	manifest.BaseURL = strings.TrimSpace(manifest.BaseURL)
	if err := validateBaseURL(manifest.BaseURL); err != nil {
		return nil, err
	}

	root := filepath.Dir(manifestPath)
	fixture := &Fixture{
		manifest: manifest,
		root:     root,
		pages:    make(map[string]ManifestPage),
		roles:    make(map[string]ManifestPage),
	}
	for _, rawPage := range manifest.Pages {
		page := rawPage
		page.Role = strings.TrimSpace(page.Role)
		page.File = strings.TrimSpace(page.File)
		page.RequestURL = strings.TrimSpace(page.RequestURL)
		if page.Role == "" || page.File == "" {
			return nil, errors.New("fixture page role and file are required")
		}
		if _, exists := fixture.roles[page.Role]; exists {
			return nil, fmt.Errorf("fixture role %s is duplicated", page.Role)
		}
		path, err := safeFixturePath(root, page.File)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			return nil, fmt.Errorf("fixture file for role %s is unavailable", page.Role)
		}
		key, err := fixtureURL(manifest.BaseURL, page.RequestURL)
		if err != nil {
			return nil, fmt.Errorf("fixture request URL for role %s is invalid: %w", page.Role, err)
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

	missing := make([]string, 0, len(required))
	for _, role := range required {
		if _, ok := fixture.roles[role]; !ok {
			missing = append(missing, role)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("fixture roles are missing: %s", strings.Join(missing, ", "))
	}
	return fixture, nil
}

// Gate0 validates the fixture directory before any parser or importer work
// starts. A missing directory or manifest is reported as every required role
// being absent so the caller receives a complete remediation list.
func Gate0(fixtureDir string) error {
	fixtureDir = strings.TrimSpace(fixtureDir)
	if fixtureDir == "" {
		return missingFixtureRolesError(errors.New("fixture directory is required"))
	}
	info, err := os.Stat(fixtureDir)
	if err != nil {
		return missingFixtureRolesError(fmt.Errorf("fixture directory %s is unavailable: %w", fixtureDir, err))
	}
	if !info.IsDir() {
		return missingFixtureRolesError(fmt.Errorf("fixture path %s is not a directory", fixtureDir))
	}
	manifestPath := filepath.Join(fixtureDir, "manifest.json")
	manifestInfo, err := os.Stat(manifestPath)
	if err != nil {
		return missingFixtureRolesError(fmt.Errorf("fixture manifest %s is unavailable: %w", manifestPath, err))
	}
	if manifestInfo.IsDir() {
		return missingFixtureRolesError(fmt.Errorf("fixture manifest %s is not a file", manifestPath))
	}
	_, err = LoadFixture(manifestPath)
	return err
}

func missingFixtureRolesError(cause error) error {
	return fmt.Errorf("%w; required roles missing: %s", cause, strings.Join(requiredRoles, ", "))
}

func validateBaseURL(raw string) error {
	base, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return errors.New("fixture base_url is invalid")
	}
	scheme := strings.ToLower(base.Scheme)
	if (scheme != "http" && scheme != "https") || base.Host == "" {
		return errors.New("fixture base_url is invalid")
	}
	return nil
}

func safeFixturePath(root, name string) (string, error) {
	cleanName := filepath.FromSlash(name)
	if filepath.IsAbs(cleanName) || filepath.VolumeName(cleanName) != "" {
		return "", errors.New("fixture file must be relative")
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	path := filepath.Join(rootAbs, cleanName)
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
	if err := validateBaseURL(baseRaw); err != nil {
		return "", err
	}
	if strings.TrimSpace(requestRaw) == "" {
		return "", errors.New("fixture request URL must be relative and non-empty")
	}
	base, _ := url.Parse(strings.TrimSpace(baseRaw))
	relative, err := url.Parse(strings.TrimSpace(requestRaw))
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
		Status:   page.Status,
		Header:   header,
		Body:     body,
		FinalURL: key,
		Kind:     fetch.OK,
	}
	if page.Status == http.StatusOK {
		if fetch.DetectChallenge(mustURL(key), header, body) != "" {
			response.Kind = fetch.Challenge
			return response, &fetch.Error{Kind: fetch.Challenge, Status: page.Status, Message: "challenge page"}
		}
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
	base, err := url.Parse(strings.TrimSpace(baseRaw))
	if err != nil || base.Scheme == "" || base.Host == "" {
		return "", errors.New("fixture base URL is invalid")
	}
	request, err := url.Parse(strings.TrimSpace(requestRaw))
	if err != nil || strings.TrimSpace(requestRaw) == "" {
		return "", errors.New("fixture request URL is invalid")
	}
	resolved := base.ResolveReference(request)
	if !strings.EqualFold(resolved.Scheme, base.Scheme) || !strings.EqualFold(resolved.Host, base.Host) {
		return "", errors.New("fixture request URL is invalid")
	}
	resolved.Fragment = ""
	return resolved.String(), nil
}
