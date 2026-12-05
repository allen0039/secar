// Package javdbapi talks to the JavDB mobile App API rather than the public
// website.
//
// The App API differs from the HTML site in three ways that matter:
//   - every request carries a `jdSignature` header derived from the Unix second
//     and a shared key: md5(str(ts) + KEY) rendered as "ts.<version>.<md5>";
//   - search and ranking responses are JSON, so no HTML parsing is involved;
//   - most endpoints need a bearer token obtained from POST /v1/sessions.
//
// The shared signing key is per-account material, never a default. Without
// MGB_JAVDB_API_KEY this client refuses to make requests, which keeps the HTML
// provider as the zero-configuration path.
package javdbapi

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
	"mgb-light/internal/importer/momo"
	"mgb-light/internal/match"
)

const (
	SourceID = "javdbapi"
	// DefaultBaseURL is the App API host used by the mobile client.
	DefaultBaseURL = "https://jdforrepam.com/api"
	// DefaultUserAgent mimics the Dart HTTP client used by the App.
	DefaultUserAgent = "Dart/3.5 (dart:io)"
	// DefaultAppVersion is sent on session creation.
	DefaultAppVersion = "1.9.29"
	// signatureVersion is the middle segment of the jdSignature header.
	signatureVersion = "1"
)

var (
	ErrAPIKeyRequired = errors.New("JavDB App API signing key is not configured (set MGB_JAVDB_API_KEY)")
	ErrLoginRequired  = errors.New("JavDB App API credentials are not configured")
	ErrBlocked        = errors.New("JavDB App API reported the account as blocked")
)

// Doer performs one HTTP request through the shared fetcher so proxying, rate
// limiting, retries, and body caps all stay consistent with other sources.
type Doer interface {
	Do(context.Context, fetch.Request) (*fetch.Response, error)
}

// Options configures one client.
type Options struct {
	BaseURL        string
	Key            string
	Username       string
	Password       string
	Token          string
	TokenExpiresAt time.Time
	// DeviceID is optional; a stable fallback is used when empty.
	DeviceID string
	// Now is injectable so tests can pin the signature timestamp.
	Now           func() time.Time
	OnToken       func(deviceID, token string, expiresAt time.Time)
	OnBlocked     func(reason string)
	OnAuthFailure func(reason string)
}

type Client struct {
	doer          Doer
	baseURL       string
	key           string
	username      string
	password      string
	deviceID      string
	now           func() time.Time
	onToken       func(deviceID, token string, expiresAt time.Time)
	onBlocked     func(reason string)
	onAuthFailure func(reason string)

	mu      sync.Mutex
	token   string
	expires time.Time
}

func New(doer Doer, opts Options) *Client {
	baseURL := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	deviceID := strings.TrimSpace(opts.DeviceID)
	if deviceID == "" {
		deviceID = "04b9534d-5118-53de-9f87-2ddded77111e"
	}
	nowFunc := opts.Now
	if nowFunc == nil {
		nowFunc = time.Now
	}
	var token string
	var expires time.Time
	if trimmed := strings.TrimSpace(opts.Token); trimmed != "" && time.Now().Before(opts.TokenExpiresAt) {
		token = trimmed
		expires = opts.TokenExpiresAt
	}
	return &Client{
		doer:          doer,
		baseURL:       baseURL,
		key:           strings.TrimSpace(opts.Key),
		username:      strings.TrimSpace(opts.Username),
		password:      opts.Password,
		deviceID:      deviceID,
		now:           nowFunc,
		onToken:       opts.OnToken,
		onBlocked:     opts.OnBlocked,
		onAuthFailure: opts.OnAuthFailure,
		token:         token,
		expires:       expires,
	}
}

// Configured reports whether a signing key is present.
func (c *Client) Configured() bool { return c != nil && c.key != "" }

// Signature returns the jdSignature header value for a moment in time. It is
// exported so an operator can verify a manually captured request.
func (c *Client) Signature(at time.Time) (string, error) {
	if c == nil || c.key == "" {
		return "", ErrAPIKeyRequired
	}
	stamp := at.Unix()
	sum := md5.Sum([]byte(strconv.FormatInt(stamp, 10) + c.key))
	return fmt.Sprintf("%d.%s.%s", stamp, signatureVersion, hex.EncodeToString(sum[:])), nil
}

type envelope struct {
	Success json.RawMessage `json:"success"`
	Message string          `json:"message"`
	Action  string          `json:"action"`
	Data    json.RawMessage `json:"data"`
}

func (e envelope) ok() bool {
	raw := strings.TrimSpace(string(e.Success))
	return raw == "1" || strings.EqualFold(raw, "true")
}

// Movie is the subset of the App API movie object that maps to the local
// catalog. Field names follow the App payload exactly.
type Movie struct {
	ID           json.RawMessage `json:"id"`
	Number       string          `json:"number"`
	Title        string          `json:"title"`
	OriginTitle  string          `json:"origin_title"`
	Score        float64         `json:"score"`
	ReviewsCount int             `json:"reviews_count"`
	CoverURL     string          `json:"cover_url"`
	PreviewImage []string        `json:"preview_images"`
	Duration     int             `json:"duration"`
	ReleaseDate  string          `json:"release_date"`
	MakerName    string          `json:"maker_name"`
	Summary      string          `json:"summary"`
	Series       string          `json:"series"`
	Actors       []Actor         `json:"actors"`
	Tags         []string        `json:"tags"`
}

type Actor struct {
	ID   json.RawMessage `json:"id"`
	Name string          `json:"name"`
}

func (m Movie) id() string { return rawID(m.ID) }

func rawID(raw json.RawMessage) string {
	value := strings.TrimSpace(string(raw))
	if value == "" || value == "null" {
		return ""
	}
	if strings.HasPrefix(value, `"`) {
		var text string
		if err := json.Unmarshal(raw, &text); err == nil {
			return text
		}
		return ""
	}
	return value
}

// ToDomain converts one App movie into the shared model. The result is always
// marked as a secondary source so the merge layer keeps AVBase authoritative.
func (m Movie) ToDomain() domain.Movie {
	code := match.NormalizeCode(m.Number)
	title := strings.TrimSpace(m.Title)
	if title == "" {
		title = code
	}
	if code == "" {
		if codes := match.ExtractCodes(title); len(codes) > 0 {
			code = codes[0]
		}
	}
	movie := domain.Movie{
		ExternalID:     m.id(),
		SourceID:       SourceID,
		NormalizedCode: code,
		Title:          title,
		Description:    strings.TrimSpace(m.Summary),
		ReleaseDate:    normalizeDate(m.ReleaseDate),
		CoverURL:       strings.TrimSpace(m.CoverURL),
		Maker:          strings.TrimSpace(m.MakerName),
		Series:         strings.TrimSpace(m.Series),
		Rating:         m.Score,
		RatingCount:    m.ReviewsCount,
		Metadata: map[string]any{
			"field_authorship": map[string]string{},
			"origin_title":     strings.TrimSpace(m.OriginTitle),
		},
	}
	if m.Duration > 0 {
		// The App reports seconds for some builds and minutes for others;
		// anything above a day is treated as seconds.
		if m.Duration > 24*60 {
			movie.DurationMinutes = m.Duration / 60
		} else {
			movie.DurationMinutes = m.Duration
		}
	}
	for _, actor := range m.Actors {
		if name := strings.TrimSpace(actor.Name); name != "" {
			movie.Performers = append(movie.Performers, domain.Performer{Name: name})
		}
	}
	for _, tag := range m.Tags {
		if value := strings.TrimSpace(tag); value != "" {
			movie.Tags = append(movie.Tags, value)
		}
	}
	if len(m.PreviewImage) > 0 {
		movie.Metadata["screenshots"] = m.PreviewImage
	}
	authorship := map[string]string{}
	for field, value := range map[string]string{
		"title":        movie.Title,
		"description":  movie.Description,
		"cover_url":    movie.CoverURL,
		"release_date": movie.ReleaseDate,
		"maker":        movie.Maker,
		"series":       movie.Series,
		"rating":       strconv.FormatFloat(movie.Rating, 'f', -1, 64),
	} {
		if value != "" && value != "0" {
			authorship[field] = SourceID
		}
	}
	movie.Metadata["field_authorship"] = authorship
	return movie
}

// Login exchanges credentials for a bearer token. It is safe to call
// repeatedly: a live cached token is reused.
func (c *Client) Login(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && time.Now().Before(c.expires) {
		return nil
	}
	if c.username == "" || c.password == "" {
		return ErrLoginRequired
	}
	query := url.Values{
		"username":           []string{c.username},
		"password":           []string{c.password},
		"device_uuid":        []string{c.deviceID},
		"device_name":        []string{"MagnetBoard"},
		"device_model":       []string{"Server"},
		"platform":           []string{"ios"},
		"system_version":     []string{"17.4"},
		"app_version":        []string{"official"},
		"app_version_number": []string{DefaultAppVersion},
		"app_channel":        []string{"official"},
	}
	headers, err := c.headers(ctx, false)
	if err != nil {
		return err
	}
	headers["Content-Type"] = "multipart/form-data; boundary=--dio-boundary-2210433284"
	response, err := c.doer.Do(ctx, fetch.Request{
		SourceID: SourceID,
		Method:   http.MethodPost,
		URL:      c.baseURL + "/v1/sessions?" + query.Encode(),
		Headers:  headers,
		Purpose:  "javdbapi_login",
		// The URL carries account credentials; keep it out of the response
		// cache so a password can never become a long-lived cache key.
		NoCache: true,
	})
	if err != nil {
		var fetchErr *fetch.Error
		if errors.As(err, &fetchErr) {
			switch fetchErr.Kind {
			case fetch.Unauthorized, fetch.Forbidden, fetch.LoginRequired:
				return ErrLoginRequired
			}
		}
		return err
	}
	if response == nil || response.Status != http.StatusOK {
		if c.onAuthFailure != nil {
			c.onAuthFailure("unexpected login status")
		}
		return ErrLoginRequired
	}
	var payload struct {
		envelope
		Data struct {
			Token     string `json:"token"`
			ExpiresAt string `json:"expires_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body, &payload); err != nil {
		return fmt.Errorf("decode JavDB App login: %w", err)
	}
	if blocked(payload.Message) || blocked(payload.Action) {
		if c.onBlocked != nil {
			c.onBlocked(firstNonEmpty(payload.Message, payload.Action))
		}
		return ErrBlocked
	}
	if !payload.ok() || strings.TrimSpace(payload.Data.Token) == "" {
		if c.onAuthFailure != nil {
			c.onAuthFailure(payload.Message)
		}
		return ErrLoginRequired
	}
	c.token = payload.Data.Token
	c.expires = time.Now().Add(30 * time.Minute)
	if stamp, parseErr := time.Parse(time.RFC3339, payload.Data.ExpiresAt); parseErr == nil {
		c.expires = stamp.Add(-2 * time.Minute)
	}
	if c.onToken != nil {
		c.onToken(c.deviceID, c.token, c.expires)
	}
	return nil
}

// Search queries /v2/search with type=video.
func (c *Client) Search(ctx context.Context, keyword string, limit int) ([]domain.Movie, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, errors.New("JavDB search keyword is required")
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	query := url.Values{
		"q": []string{keyword}, "type": []string{"video"},
		"page": []string{"1"}, "limit": []string{strconv.Itoa(limit)},
	}
	var payload struct {
		Data struct {
			Movies []Movie `json:"movies"`
		} `json:"data"`
	}
	if err := c.get(ctx, "/v2/search?"+query.Encode(), true, "javdbapi_search", &payload); err != nil {
		return nil, err
	}
	movies := make([]domain.Movie, 0, len(payload.Data.Movies))
	for _, item := range payload.Data.Movies {
		movie := item.ToDomain()
		if movie.NormalizedCode == "" && movie.ExternalID == "" {
			continue
		}
		if movie.ExternalID != "" {
			movie.URL = c.movieURL(movie.ExternalID)
		}
		movies = append(movies, movie)
	}
	return movies, nil
}

// Detail fetches /v2/movies/{id}.
func (c *Client) Detail(ctx context.Context, id string) (*domain.Movie, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("JavDB movie id is required")
	}
	var payload struct {
		Data Movie `json:"data"`
	}
	if err := c.get(ctx, "/v2/movies/"+url.PathEscape(id), true, "javdbapi_detail", &payload); err != nil {
		return nil, err
	}
	movie := payload.Data.ToDomain()
	if movie.NormalizedCode == "" && movie.Title == "" {
		return nil, errors.New("JavDB App API returned an empty movie")
	}
	movie.URL = c.movieURL(id)
	return &movie, nil
}

// Magnets fetches /v1/movies/{id}/magnets. The App API allows anonymous access
// to this endpoint for public titles, so no token is attached.
func (c *Client) Magnets(ctx context.Context, id string) ([]string, error) {
	items, err := c.MagnetsDetailed(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.URI)
	}
	return out, nil
}

// MagnetsDetailed fetches /v1/movies/{id}/magnets with size and quality tags
// while staying anonymous.
func (c *Client) MagnetsDetailed(ctx context.Context, id string) ([]domain.RemoteMagnet, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("JavDB movie id is required")
	}
	var payload struct {
		Data struct {
			Magnets []struct {
				Hash      string          `json:"hash"`
				Link      string          `json:"link"`
				URL       string          `json:"url"`
				Name      string          `json:"name"`
				Title     string          `json:"title"`
				Size      json.RawMessage `json:"size"`
				SizeText  string          `json:"size_text"`
				HD        bool            `json:"hd"`
				CNSub     bool            `json:"cnsub"`
				Subtitle  bool            `json:"subtitle"`
				Datetime  string          `json:"datetime"`
				CreatedAt string          `json:"created_at"`
			} `json:"magnets"`
		} `json:"data"`
	}
	if err := c.get(ctx, "/v1/movies/"+url.PathEscape(id)+"/magnets", false, "javdbapi_magnets", &payload); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []domain.RemoteMagnet
	for _, magnet := range payload.Data.Magnets {
		link := firstNonEmpty(magnet.Link, magnet.URL)
		if link == "" && magnet.Hash != "" {
			link = "magnet:?xt=urn:btih:" + strings.TrimSpace(magnet.Hash)
		}
		if link == "" {
			continue
		}
		hash := strings.ToLower(strings.TrimSpace(magnet.Hash))
		name := firstNonEmpty(magnet.Name, magnet.Title)
		if parsed, err := momo.ParseMagnet(link); err == nil {
			if hash == "" {
				hash = parsed.Infohash
			}
			if name == "" {
				name = parsed.Display
			}
		}
		key := hash
		if key == "" {
			key = link
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		sizeBytes, sizeText := parseAPISize(magnet.Size, magnet.SizeText)
		out = append(out, domain.RemoteMagnet{
			URI:         link,
			Hash:        hash,
			Name:        name,
			SizeText:    sizeText,
			SizeBytes:   sizeBytes,
			HD:          magnet.HD,
			Subtitle:    magnet.CNSub || magnet.Subtitle,
			PublishedAt: normalizeDate(firstNonEmpty(magnet.Datetime, magnet.CreatedAt)),
		})
	}
	return out, nil
}

func parseAPISize(raw json.RawMessage, text string) (int64, string) {
	text = strings.TrimSpace(text)
	trimmed := strings.TrimSpace(string(raw))
	if trimmed != "" && trimmed != "null" {
		if strings.HasPrefix(trimmed, `"`) {
			var sizeStr string
			if err := json.Unmarshal(raw, &sizeStr); err == nil && strings.TrimSpace(sizeStr) != "" {
				if text == "" {
					text = strings.TrimSpace(sizeStr)
				}
				if bytes, _ := momo.ParseSize(sizeStr); bytes > 0 {
					return bytes, text
				}
			}
		} else if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil && n > 0 {
			return n, text
		}
	}
	if text != "" {
		bytes, _ := momo.ParseSize(text)
		return bytes, text
	}
	return 0, ""
}

// Ranking fetches /v1/movies/top and returns the normalized movie list.
func (c *Client) Ranking(ctx context.Context, rankingType string, page, limit int) ([]domain.Movie, error) {
	return c.rankingWithValue(ctx, rankingType, "", page, limit)
}

// Top250 fetches the Top 250 ranking for all time or a specific release year.
func (c *Client) Top250(ctx context.Context, year string, page, limit int) ([]domain.Movie, error) {
	year = strings.TrimSpace(year)
	if year == "" || strings.EqualFold(year, "all") {
		return c.rankingWithValue(ctx, "all", "", page, limit)
	}
	return c.rankingWithValue(ctx, "year", year, page, limit)
}

func (c *Client) rankingWithValue(ctx context.Context, rankingType, typeValue string, page, limit int) ([]domain.Movie, error) {
	if page <= 0 {
		page = 1
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rankingType = strings.TrimSpace(rankingType)
	if rankingType == "" {
		rankingType = "all"
	}
	query := url.Values{
		"type": []string{rankingType}, "type_value": []string{strings.TrimSpace(typeValue)},
		"page": []string{strconv.Itoa(page)}, "limit": []string{strconv.Itoa(limit)},
		"start_rank": []string{"1"}, "ignore_watched": []string{"false"},
	}
	var payload struct {
		Data struct {
			Movies []Movie `json:"movies"`
		} `json:"data"`
	}
	if err := c.get(ctx, "/v1/movies/top?"+query.Encode(), true, "javdbapi_ranking", &payload); err != nil {
		return nil, err
	}
	movies := make([]domain.Movie, 0, len(payload.Data.Movies))
	for _, item := range payload.Data.Movies {
		movie := item.ToDomain()
		if movie.ExternalID != "" {
			movie.URL = c.movieURL(movie.ExternalID)
		}
		movies = append(movies, movie)
	}
	return movies, nil
}

func (c *Client) movieURL(id string) string {
	return "https://javdb.com/v/" + url.PathEscape(id)
}

func (c *Client) get(ctx context.Context, path string, authenticated bool, purpose string, target any) error {
	if !c.Configured() {
		return ErrAPIKeyRequired
	}
	// A token can be invalidated mid-flight. Retry once after a fresh login,
	// then give up: the previous recursive call could loop forever when the
	// server kept returning 401 after a "successful" login.
	for attempt := 0; attempt < 2; attempt++ {
		headers, err := c.headers(ctx, authenticated)
		if err != nil {
			return err
		}
		response, err := c.doer.Do(ctx, fetch.Request{
			SourceID: SourceID,
			Method:   http.MethodGet,
			URL:      c.baseURL + path,
			Headers:  headers,
			Purpose:  purpose,
			// Authenticated responses carry a bearer token and may differ by
			// account; never let them enter the shared response cache.
			NoCache: authenticated,
		})
		unauthorized := response != nil && response.Status == http.StatusUnauthorized
		if !unauthorized && err != nil {
			var fetchErr *fetch.Error
			unauthorized = errors.As(err, &fetchErr) && fetchErr.Kind == fetch.Unauthorized
		}
		if unauthorized {
			c.invalidate()
			if !authenticated {
				return ErrLoginRequired
			}
			if attempt == 1 {
				return ErrLoginRequired
			}
			if loginErr := c.Login(ctx); loginErr != nil {
				return loginErr
			}
			continue
		}
		if err != nil {
			return err
		}
		if response == nil {
			return errors.New("JavDB App API returned no response")
		}
		if response.Status != http.StatusOK {
			return fmt.Errorf("JavDB App API status %d", response.Status)
		}
		var probe envelope
		if err := json.Unmarshal(response.Body, &probe); err != nil {
			return fmt.Errorf("decode JavDB App API envelope: %w", err)
		}
		if blocked(probe.Message) || blocked(probe.Action) {
			c.invalidate()
			if c.onBlocked != nil {
				c.onBlocked(firstNonEmpty(probe.Message, probe.Action))
			}
			return ErrBlocked
		}
		if !probe.ok() {
			message := strings.TrimSpace(probe.Message)
			if message == "" {
				message = "request was rejected"
			}
			return fmt.Errorf("JavDB App API: %s", message)
		}
		return json.Unmarshal(response.Body, target)
	}
	return ErrLoginRequired
}

func (c *Client) headers(ctx context.Context, authenticated bool) (map[string]string, error) {
	signature, err := c.Signature(c.now())
	if err != nil {
		return nil, err
	}
	headers := map[string]string{
		"jdSignature":     signature,
		"User-Agent":      DefaultUserAgent,
		"Accept-Language": "ja",
		"Content-Type":    "application/json",
	}
	// Endpoints that prefer a token still work anonymously for public titles.
	// Only attempt a login when credentials exist, so an operator can run the
	// App API without an account.
	if authenticated && c.username != "" && c.password != "" {
		if err := c.Login(ctx); err != nil {
			return nil, err
		}
		c.mu.Lock()
		token := c.token
		c.mu.Unlock()
		if token != "" {
			headers["Authorization"] = "Bearer " + token
		}
	}
	return headers, nil
}

func (c *Client) invalidate() {
	c.mu.Lock()
	c.token = ""
	c.expires = time.Time{}
	c.mu.Unlock()
}

// blocked detects the App API's account-suspension wording.
func blocked(message string) bool {
	lower := strings.ToLower(message)
	for _, marker := range []string{"banned", "suspended", "blocked", "disabled", "封禁", "封號", "封号", "停權", "停权"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// normalizeDate keeps the leading YYYY-MM-DD from a timestamp.
func normalizeDate(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 10 && value[4] == '-' && value[7] == '-' {
		return value[:10]
	}
	return value
}
