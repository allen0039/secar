package avfan

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/PuerkitoBio/goquery"

	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
	"mgb-light/internal/match"
)

const SourceID = "avfan"

type Fetcher interface {
	Get(ctx context.Context, req fetch.Request) (*fetch.Response, error)
}

type Client struct {
	fetcher Fetcher
	baseURL string
	cookie  string
}

func New(fetcher Fetcher, baseURL string) *Client {
	return &Client{fetcher: fetcher, baseURL: strings.TrimRight(baseURL, "/")}
}

func (c *Client) WithCookie(cookie string) *Client {
	copied := *c
	copied.cookie = NormalizeCookie(cookie)
	return &copied
}

func NormalizeCookie(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return value
	}
	value = strings.ReplaceAll(value, "\r\n", "\n")
	if index := strings.Index(strings.ToLower(value), "cookie:"); index >= 0 {
		value = strings.TrimSpace(value[index+len("cookie:"):])
		value = strings.Trim(value, "'\"")
		if cut := strings.IndexAny(value, "'\""); cut >= 0 {
			value = value[:cut]
		}
	}
	parsed := make(map[string]string)
	for _, part := range strings.FieldsFunc(value, func(r rune) bool {
		return r == ';' || r == '\n'
	}) {
		name, session, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		name = strings.ToLower(strings.TrimSpace(name))
		session = strings.TrimSpace(session)
		if session == "" {
			continue
		}
		switch name {
		case "sess_af", "remember_token":
			parsed[name] = session
		}
	}
	parts := make([]string, 0, 2)
	if session := parsed["sess_af"]; session != "" {
		parts = append(parts, "sess_af="+session)
	}
	if token := parsed["remember_token"]; token != "" {
		parts = append(parts, "remember_token="+token)
	}
	if len(parts) > 0 {
		return strings.Join(parts, "; ")
	}
	if !looksLikeCookieHeader(value) {
		return "sess_af=" + value
	}
	return value
}

func HasRememberToken(cookie string) bool {
	for _, part := range strings.Split(cookie, ";") {
		name, token, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok && strings.EqualFold(strings.TrimSpace(name), "remember_token") && strings.TrimSpace(token) != "" {
			return true
		}
	}
	return false
}

func looksLikeCookieHeader(value string) bool {
	for _, part := range strings.FieldsFunc(value, func(r rune) bool {
		return r == ';' || r == '\n'
	}) {
		name, _, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		valid := true
		for _, char := range name {
			if !unicode.IsLetter(char) && !unicode.IsDigit(char) && char != '_' && char != '-' && char != '.' {
				valid = false
				break
			}
		}
		if valid {
			return true
		}
	}
	return false
}

func (c *Client) headers() map[string]string {
	if c.cookie == "" {
		return nil
	}
	return map[string]string{"Cookie": c.cookie}
}

var rankingPaths = map[string]struct {
	canonical string
	path      string
}{
	"hot_24h":       {"hot_24h", "/en/rankings/last_24hrs"},
	"last_24hrs":    {"hot_24h", "/en/rankings/last_24hrs"},
	"hot_7d":        {"hot_7d", "/en/rankings/last_7days"},
	"last_7days":    {"hot_7d", "/en/rankings/last_7days"},
	"hot_30d":       {"hot_30d", "/en/rankings/last_30days"},
	"last_30days":   {"hot_30d", "/en/rankings/last_30days"},
	"fanza_ranking": {"fanza_ranking", "/en/rankings/fanza_ranking"},
	"fanza":         {"fanza_ranking", "/en/rankings/fanza_ranking"},
}

func SupportedKind(kind string) bool {
	_, ok := rankingPaths[strings.ToLower(strings.TrimSpace(kind))]
	return ok
}

func CanonicalKind(kind string) string {
	if entry, ok := rankingPaths[strings.ToLower(strings.TrimSpace(kind))]; ok {
		return entry.canonical
	}
	return ""
}

func (c *Client) Ranking(ctx context.Context, kind string, page int) (*domain.Ranking, error) {
	entry, ok := rankingPaths[strings.ToLower(strings.TrimSpace(kind))]
	if !ok {
		return nil, fmt.Errorf("unsupported AVFan ranking kind %q", kind)
	}
	if page <= 0 {
		page = 1
	}
	query := ""
	if page > 1 {
		query = "?page=" + strconv.Itoa(page)
	}
	response, err := c.fetcher.Get(ctx, fetch.Request{
		SourceID: SourceID,
		URL:      c.baseURL + entry.path + query,
		Purpose:  "avfan_ranking_" + entry.canonical,
		Headers:  c.headers(),
	})
	if err != nil {
		return nil, err
	}
	entries, err := parseList(response.Body, c.baseURL)
	if err != nil {
		return nil, fmt.Errorf("parse AVFan ranking: %w", err)
	}
	if len(entries) == 0 {
		return nil, &fetch.Error{Kind: fetch.ParseError, Message: "AVFan ranking returned no entries"}
	}
	sum := sha256.Sum256(response.Body)
	return &domain.Ranking{
		SourceID:   SourceID,
		Kind:       entry.canonical,
		CapturedAt: time.Now().UTC(),
		Page:       page,
		RawHash:    hex.EncodeToString(sum[:]),
		Entries:    entries,
	}, nil
}

func (c *Client) Search(ctx context.Context, code string) ([]domain.Movie, error) {
	query := url.QueryEscape(strings.TrimSpace(code))
	response, err := c.fetcher.Get(ctx, fetch.Request{
		SourceID: SourceID,
		URL:      c.baseURL + "/search?q=" + query,
		Purpose:  "avfan_search",
		Headers:  c.headers(),
	})
	if err != nil {
		return nil, err
	}
	entries, err := parseList(response.Body, c.baseURL)
	if err != nil {
		return nil, fmt.Errorf("parse AVFan search: %w", err)
	}
	movies := make([]domain.Movie, 0, len(entries))
	for _, entry := range entries {
		movies = append(movies, entry.Movie)
	}
	return movies, nil
}

func (c *Client) Detail(ctx context.Context, externalID string) (*domain.Movie, error) {
	externalID = strings.TrimSpace(externalID)
	if externalID == "" || strings.ContainsAny(externalID, "/?#") {
		return nil, errors.New("invalid AVFan movie id")
	}
	movieURL := c.baseURL + "/en/movies/" + url.PathEscape(externalID)
	response, err := c.fetcher.Get(ctx, fetch.Request{
		SourceID: SourceID,
		URL:      movieURL,
		Purpose:  "avfan_detail",
		Headers:  c.headers(),
	})
	if err != nil {
		return nil, err
	}
	movie, err := parseDetail(response.Body, c.baseURL)
	if err != nil {
		return nil, fmt.Errorf("parse AVFan detail: %w", err)
	}
	movie.ExternalID = externalID
	movie.SourceID = SourceID
	movie.URL = movieURL
	return movie, nil
}

func (c *Client) CheckSession(ctx context.Context) (bool, error) {
	response, err := c.fetcher.Get(ctx, fetch.Request{
		SourceID: SourceID,
		URL:      c.baseURL + "/en/sign_in",
		Purpose:  "avfan_login_check",
		Headers:  c.headers(),
		NoCache:  true,
	})
	if err != nil {
		var fetchErr *fetch.Error
		if errors.As(err, &fetchErr) && fetchErr.Kind == fetch.LoginRequired {
			return false, nil
		}
		return false, err
	}
	finalURL, err := url.Parse(response.FinalURL)
	if err != nil {
		return false, err
	}
	path := strings.ToLower(finalURL.Path)
	if strings.Contains(path, "sign_in") || strings.Contains(path, "login") {
		return false, nil
	}
	return true, nil
}

type videoObject struct {
	Context      any    `json:"@context"`
	Type         any    `json:"@type"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	ThumbnailURL string `json:"thumbnailUrl"`
	ContentURL   string `json:"contentUrl"`
	URL          string `json:"url"`
	UploadDate   string `json:"uploadDate"`
	Duration     string `json:"duration"`
	Rating       *struct {
		RatingValue any `json:"ratingValue"`
		RatingCount any `json:"ratingCount"`
	} `json:"aggregateRating"`
}

func parseDetail(body []byte, baseURL string) (*domain.Movie, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	movie := &domain.Movie{
		SourceID: SourceID,
		Metadata: map[string]any{},
	}
	video, foundVideo := findVideoObject(doc)
	if foundVideo {
		movie.Title = strings.TrimSpace(video.Name)
		movie.Description = htmlText(video.Description)
		movie.CoverURL = strings.TrimSpace(video.ThumbnailURL)
		if strings.TrimSpace(video.ContentURL) != "" {
			movie.Metadata["trailer_url"] = strings.TrimSpace(video.ContentURL)
		}
		if movie.CoverURL == "" {
			movie.CoverURL = strings.TrimSpace(doc.Find(`meta[property="og:image"]`).AttrOr("content", ""))
		}
		movie.ReleaseDate = dateOnly(video.UploadDate)
		movie.DurationMinutes = parseDuration(video.Duration)
		if video.Rating != nil {
			movie.Rating = numberValue(video.Rating.RatingValue)
			movie.RatingCount = int(numberValue(video.Rating.RatingCount))
		}
	} else {
		movie.ParseWarnings = append(movie.ParseWarnings, "missing_video_object")
		movie.Title = strings.TrimSpace(doc.Find("h1").First().Text())
		if movie.Title == "" {
			movie.Title = strings.TrimSpace(doc.Find(`meta[property="og:title"]`).AttrOr("content", ""))
			movie.Title = strings.TrimSuffix(movie.Title, " | AVFan")
		}
		movie.CoverURL = strings.TrimSpace(doc.Find(`meta[property="og:image"]`).AttrOr("content", ""))
	}
	if movie.Title == "" {
		movie.Title = strings.TrimSpace(doc.Find("h1").First().Text())
	}
	if movie.Description == "" {
		movie.Description = htmlText(doc.Find(`meta[property="og:description"]`).AttrOr("content", ""))
	}
	if movie.CoverURL == "" {
		movie.CoverURL = strings.TrimSpace(doc.Find(`meta[property="og:image"]`).AttrOr("content", ""))
	}
	if images := sampleImages(doc, baseURL); len(images) > 0 {
		movie.Metadata["screenshots"] = images
	}

	info, cast, tags, _ := parseInfo(doc)
	if released := normalizeDate(info["released date"]); released != "" {
		movie.ReleaseDate = released
	}
	if movie.DurationMinutes == 0 {
		movie.DurationMinutes = parseDuration(info["duration"])
	}
	movie.Maker = strings.TrimSpace(info["maker"])
	movie.Publisher = strings.TrimSpace(info["publisher"])
	movie.Series = strings.TrimSpace(info["series"])
	movie.Directors = splitValues(info["director"])
	if len(cast) > 0 {
		movie.Performers = cast
	} else if value := strings.TrimSpace(info["cast"]); value != "" {
		for _, name := range splitValues(value) {
			movie.Performers = append(movie.Performers, domain.Performer{Name: name})
		}
	}
	if len(tags) > 0 {
		movie.Tags = tags
	} else {
		movie.Tags = splitValues(info["tags"])
	}

	code := strings.TrimSpace(doc.Find("[data-number]").First().AttrOr("data-number", ""))
	if code == "" {
		code = strings.TrimSpace(info["number"])
	}
	if code == "" {
		if codes := match.ExtractCodes(movie.Title); len(codes) > 0 {
			code = codes[0]
		}
	}
	movie.NormalizedCode = match.NormalizeCode(code)

	if movie.NormalizedCode == "" {
		movie.ParseWarnings = append(movie.ParseWarnings, "missing_number")
	}
	if movie.Title == "" {
		movie.ParseWarnings = append(movie.ParseWarnings, "missing_title")
	}
	if movie.ReleaseDate == "" {
		movie.ParseWarnings = append(movie.ParseWarnings, "missing_release_date")
	}
	if movie.DurationMinutes == 0 {
		movie.ParseWarnings = append(movie.ParseWarnings, "missing_duration")
	}
	if movie.Rating == 0 {
		movie.ParseWarnings = append(movie.ParseWarnings, "missing_rating")
	}
	if movie.RatingCount == 0 {
		movie.ParseWarnings = append(movie.ParseWarnings, "missing_rating_count")
	}
	if movie.Maker == "" {
		movie.ParseWarnings = append(movie.ParseWarnings, "missing_maker")
	}
	if movie.Publisher == "" {
		movie.ParseWarnings = append(movie.ParseWarnings, "missing_publisher")
	}
	if movie.Series == "" {
		movie.ParseWarnings = append(movie.ParseWarnings, "missing_series")
	}
	if len(movie.Directors) == 0 {
		movie.ParseWarnings = append(movie.ParseWarnings, "missing_director")
	}
	if len(movie.Performers) == 0 {
		movie.ParseWarnings = append(movie.ParseWarnings, "missing_cast")
	}
	if len(movie.Tags) == 0 {
		movie.ParseWarnings = append(movie.ParseWarnings, "missing_tags")
	}
	if movie.CoverURL == "" {
		movie.ParseWarnings = append(movie.ParseWarnings, "missing_cover")
	}
	if movie.Description == "" {
		movie.ParseWarnings = append(movie.ParseWarnings, "missing_description")
	}
	return movie, nil
}

func sampleImages(doc *goquery.Document, baseURL string) []string {
	seen := map[string]bool{}
	images := make([]string, 0, 8)
	doc.Find(`a[data-fancybox="gallery"][data-caption], a[data-fancybox="gallery"]`).Each(func(_ int, item *goquery.Selection) {
		caption := strings.ToLower(strings.TrimSpace(item.AttrOr("data-caption", "")))
		if caption == "cover" || caption == "trailer" {
			return
		}
		raw := strings.TrimSpace(item.AttrOr("href", ""))
		if raw == "" {
			image := item.Find("img").First()
			for _, attribute := range []string{"data-src", "data-original", "src"} {
				if value := strings.TrimSpace(image.AttrOr(attribute, "")); value != "" {
					raw = value
					break
				}
			}
		}
		resolved := absoluteURL(baseURL, raw)
		lower := strings.ToLower(resolved)
		if resolved == "" ||
			(!strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://")) ||
			seen[resolved] {
			return
		}
		seen[resolved] = true
		images = append(images, resolved)
	})
	return images
}

func findVideoObject(doc *goquery.Document) (videoObject, bool) {
	var result videoObject
	found := false
	doc.Find(`script[type="application/ld+json"]`).EachWithBreak(func(_ int, script *goquery.Selection) bool {
		raw := strings.TrimSpace(script.Text())
		if raw == "" {
			return true
		}
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.UseNumber()
		var root any
		if err := decoder.Decode(&root); err != nil {
			return true
		}
		object, ok := findVideoObjectValue(root)
		if !ok {
			return true
		}
		encoded, err := json.Marshal(object)
		if err != nil {
			return true
		}
		if err := json.Unmarshal(encoded, &result); err != nil {
			return true
		}
		found = true
		return false
	})
	return result, found
}

func findVideoObjectValue(value any) (map[string]any, bool) {
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			if found, ok := findVideoObjectValue(item); ok {
				return found, true
			}
		}
	case map[string]any:
		if jsonTypeContains(typed["@type"], "VideoObject") {
			return typed, true
		}
		for _, key := range []string{"@graph", "mainEntity", "mainEntityOfPage", "itemListElement"} {
			if child, exists := typed[key]; exists {
				if found, ok := findVideoObjectValue(child); ok {
					return found, true
				}
			}
		}
	}
	return nil, false
}

func jsonTypeContains(value any, want string) bool {
	switch typed := value.(type) {
	case string:
		return schemaTypeName(typed) == want
	case []any:
		for _, item := range typed {
			if text, ok := item.(string); ok && schemaTypeName(text) == want {
				return true
			}
		}
	}
	return false
}

func schemaTypeName(value string) string {
	value = strings.TrimSpace(value)
	if index := strings.LastIndexAny(value, "/#"); index >= 0 {
		value = value[index+1:]
	}
	if index := strings.LastIndex(value, ":"); index >= 0 {
		value = value[index+1:]
	}
	return value
}

func parseInfo(doc *goquery.Document) (map[string]string, []domain.Performer, []string, bool) {
	info := make(map[string]string)
	var cast []domain.Performer
	var tags []string
	hasDL := false
	doc.Find("dl dt").Each(func(_ int, dt *goquery.Selection) {
		label := normalizeLabel(dt.Text())
		dd := dt.NextFiltered("dd").First()
		if label == "" || dd.Length() == 0 {
			return
		}
		hasDL = true
		value := strings.TrimSpace(dd.Text())
		if value != "" {
			info[label] = value
		}
		if label == "cast" {
			dd.Find("a").Each(func(_ int, anchor *goquery.Selection) {
				name := strings.TrimSpace(anchor.Text())
				if name == "" {
					return
				}
				gender := ""
				class, _ := anchor.Attr("class")
				if strings.Contains(" "+class+" ", " female ") {
					gender = "female"
				} else if strings.Contains(" "+class+" ", " male ") {
					gender = "male"
				}
				cast = append(cast, domain.Performer{Name: name, Gender: gender})
			})
		}
		if label == "tags" {
			dd.Find("a").Each(func(_ int, anchor *goquery.Selection) {
				if tag := strings.TrimSpace(anchor.Text()); tag != "" {
					tags = append(tags, tag)
				}
			})
		}
	})
	if hasDL {
		return info, uniquePerformers(cast), uniqueStrings(tags), false
	}
	doc.Find("ul li").Each(func(_ int, item *goquery.Selection) {
		text := cleanText(item.Text())
		if text == "" {
			return
		}
		label, value := "", ""
		if strong := item.Find("strong").First(); strong.Length() > 0 {
			label = normalizeLabel(strong.Text())
			value = strings.TrimSpace(strings.TrimPrefix(text, cleanText(strong.Text())))
			value = strings.TrimLeft(value, ":：")
		} else if parts := strings.SplitN(text, ":", 2); len(parts) == 2 {
			label, value = normalizeLabel(parts[0]), strings.TrimSpace(parts[1])
		} else if parts := strings.SplitN(text, "：", 2); len(parts) == 2 {
			label, value = normalizeLabel(parts[0]), strings.TrimSpace(parts[1])
		}
		if label == "" || value == "" {
			return
		}
		info[label] = value
	})
	return info, uniquePerformers(cast), uniqueStrings(tags), true
}

func normalizeLabel(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.Trim(value, ":：")
	value = strings.Join(strings.Fields(value), " ")
	return value
}

func parseList(body []byte, baseURL string) ([]domain.RankingEntry, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	var entries []domain.RankingEntry
	positions := make(map[string]int)
	doc.Find(`a[href*="/movies/"]`).Each(func(_ int, selection *goquery.Selection) {
		href := selection.AttrOr("href", "")
		title := strings.TrimSpace(selection.AttrOr("title", ""))
		if title == "" {
			return
		}
		externalID := movieIDFromHref(href)
		if externalID == "" {
			return
		}
		movie := domain.Movie{
			SourceID:   SourceID,
			ExternalID: externalID,
			URL:        absoluteURL(baseURL, href),
			Title:      title,
		}
		date := dateFromSelection(selection)
		if date != "" {
			movie.ReleaseDate = date
		} else {
			movie.ParseWarnings = append(movie.ParseWarnings, "missing_release_date")
		}
		codes := match.ExtractCodes(title)
		if len(codes) == 0 {
			codes = match.ExtractCodes(selection.Find("strong").First().Text())
		}
		if len(codes) > 0 {
			movie.NormalizedCode = codes[0]
			movie.Title = stripCodePrefix(title, codes[0])
		} else {
			movie.ParseWarnings = append(movie.ParseWarnings, "missing_number")
		}
		if movie.Title == "" {
			movie.ParseWarnings = append(movie.ParseWarnings, "missing_title")
		}
		image := imageFromSelection(selection)
		if image != nil {
			movie.CoverURL = strings.TrimSpace(image.AttrOr("src", ""))
			if movie.CoverURL == "" {
				movie.CoverURL = strings.TrimSpace(image.AttrOr("data-src", ""))
			}
		}
		if movie.CoverURL == "" {
			movie.ParseWarnings = append(movie.ParseWarnings, "missing_cover")
		}
		if index, exists := positions[externalID]; exists {
			mergeListMovie(&entries[index].Movie, movie)
			return
		}
		positions[externalID] = len(entries)
		entries = append(entries, domain.RankingEntry{Rank: len(entries) + 1, Movie: movie})
	})
	return entries, nil
}

func mergeListMovie(destination *domain.Movie, source domain.Movie) {
	if destination.Title == "" && source.Title != "" {
		destination.Title = source.Title
		destination.ParseWarnings = removeWarning(destination.ParseWarnings, "missing_title")
	}
	if destination.NormalizedCode == "" && source.NormalizedCode != "" {
		destination.NormalizedCode = source.NormalizedCode
		destination.ParseWarnings = removeWarning(destination.ParseWarnings, "missing_number")
	}
	if destination.ReleaseDate == "" && source.ReleaseDate != "" {
		destination.ReleaseDate = source.ReleaseDate
		destination.ParseWarnings = removeWarning(destination.ParseWarnings, "missing_release_date")
	}
	if destination.CoverURL == "" && source.CoverURL != "" {
		destination.CoverURL = source.CoverURL
		destination.ParseWarnings = removeWarning(destination.ParseWarnings, "missing_cover")
	}
	if destination.URL == "" && source.URL != "" {
		destination.URL = source.URL
	}
}

func removeWarning(warnings []string, target string) []string {
	out := warnings[:0]
	for _, warning := range warnings {
		if warning != target {
			out = append(out, warning)
		}
	}
	return out
}

var (
	movieHrefPattern = regexp.MustCompile(`/movies/([^/?#]+)`)
	datePattern      = regexp.MustCompile(`\b\d{2}/\d{2}/\d{4}\b`)
)

func movieIDFromHref(href string) string {
	captures := movieHrefPattern.FindStringSubmatch(href)
	if len(captures) != 2 {
		return ""
	}
	return captures[1]
}

func dateFromSelection(selection *goquery.Selection) string {
	return uniqueDate(selection.Text())
}

func uniqueDate(text string) string {
	seen := make(map[string]bool)
	for _, raw := range datePattern.FindAllString(text, -1) {
		if date := normalizeDate(raw); date != "" {
			seen[date] = true
		}
	}
	if len(seen) != 1 {
		return ""
	}
	for date := range seen {
		return date
	}
	return ""
}

func imageFromSelection(selection *goquery.Selection) *goquery.Selection {
	if image := selection.Find("img").First(); image.Length() > 0 {
		return image
	}
	externalID := movieIDFromHref(selection.AttrOr("href", ""))
	if externalID == "" {
		return nil
	}
	var image *goquery.Selection
	selection.Parent().Find(`a[href*="/movies/"]`).EachWithBreak(func(_ int, anchor *goquery.Selection) bool {
		if movieIDFromHref(anchor.AttrOr("href", "")) != externalID {
			return true
		}
		if candidate := anchor.Find("img").First(); candidate.Length() > 0 {
			image = candidate
			return false
		}
		return true
	})
	return image
}

func absoluteURL(baseURL, href string) string {
	parsed, err := url.Parse(href)
	if err != nil {
		return href
	}
	if parsed.IsAbs() {
		return parsed.String()
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return href
	}
	return base.ResolveReference(parsed).String()
}

func stripCodePrefix(title, code string) string {
	value := strings.TrimSpace(title)
	upper := strings.ToUpper(value)
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" {
		return value
	}
	variants := []string{code}
	compact := strings.ReplaceAll(code, "-", "")
	if compact != code {
		variants = append(variants, compact)
	}
	openers := []string{"[", "【", "("}
	closers := []string{"]", "】", ")"}
	for _, variant := range variants {
		for index := range openers {
			prefix := openers[index] + variant + closers[index]
			if strings.HasPrefix(upper, prefix) {
				return strings.TrimSpace(value[len(prefix):])
			}
		}
	}
	for _, variant := range variants {
		if !strings.HasPrefix(upper, variant) {
			continue
		}
		rest := value[len(variant):]
		if consumesCodeBoundary(rest) {
			return strings.TrimSpace(rest)
		}
	}
	return value
}

func consumesCodeBoundary(rest string) bool {
	if rest == "" {
		return true
	}
	first, _ := utf8.DecodeRuneInString(rest)
	return unicode.IsSpace(first) || strings.ContainsRune("-_.:：|/\\[]()（）【】", first)
}

func normalizeDate(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	for _, layout := range []string{"01/02/2006", "2006-01-02", "2006/01/02"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.Format("2006-01-02")
		}
	}
	return ""
}

func dateOnly(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 10 {
		if parsed, err := time.Parse("2006-01-02", value[:10]); err == nil {
			return parsed.Format("2006-01-02")
		}
	}
	return ""
}

var isoDuration = regexp.MustCompile(`(?i)^PT(?:(\d+)H)?(?:(\d+)M)?$`)
var minuteDuration = regexp.MustCompile(`(?i)(\d+)\s*(?:mins?|minutes?)`)

func parseDuration(value string) int {
	value = strings.TrimSpace(value)
	if captures := isoDuration.FindStringSubmatch(value); len(captures) == 3 {
		hours, _ := strconv.Atoi(captures[1])
		minutes, _ := strconv.Atoi(captures[2])
		return hours*60 + minutes
	}
	if captures := minuteDuration.FindStringSubmatch(value); len(captures) == 2 {
		minutes, _ := strconv.Atoi(captures[1])
		return minutes
	}
	return 0
}

func numberValue(value any) float64 {
	switch typed := value.(type) {
	case float64:
		return typed
	case int:
		return float64(typed)
	case json.Number:
		parsed, _ := typed.Float64()
		return parsed
	case string:
		parsed, _ := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		return parsed
	}
	return 0
}

func htmlText(value string) string {
	if value == "" {
		return ""
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(value))
	if err != nil {
		return cleanText(value)
	}
	return cleanText(doc.Text())
}

func cleanText(value string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
}

func splitValues(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == '、' || r == '，' || r == ';'
	})
	var out []string
	for _, item := range fields {
		if item = cleanText(item); item != "" {
			out = append(out, item)
		}
	}
	return uniqueStrings(out)
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]bool)
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func uniquePerformers(values []domain.Performer) []domain.Performer {
	seen := make(map[string]bool)
	out := make([]domain.Performer, 0, len(values))
	for _, value := range values {
		key := value.Name + "\x00" + value.Gender
		if value.Name == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, value)
	}
	return out
}
