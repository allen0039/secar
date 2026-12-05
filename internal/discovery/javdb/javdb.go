// Package javdb implements an optional secondary metadata and discovery
// provider. It deliberately exposes plain domain.Movie values so the primary
// provider's fields remain authoritative when the two are merged.
package javdb

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
	"mgb-light/internal/importer/momo"
	"mgb-light/internal/match"
)

const (
	SourceID         = "javdb"
	DefaultUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

var (
	isoDateRE     = regexp.MustCompile(`(\d{4})[-/.](\d{2})[-/.](\d{2})`)
	sizeTokenRE   = regexp.MustCompile(`(?i)([0-9]+(?:\.[0-9]+)?)\s*(TB|GB|MB|KB|TIB|GIB|MIB|KIB|B)\b`)
	floatNumberRE = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)`)
)

type RankingSpec struct {
	Category string
	Period   string
	Year     string
	Page     int
}

type Fetcher interface {
	Get(context.Context, fetch.Request) (*fetch.Response, error)
}

type Client struct {
	fetcher Fetcher
	baseURL string
	cookie  string
}

func New(fetcher Fetcher, baseURL string) *Client {
	return &Client{
		fetcher: fetcher,
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
	}
}

func (c *Client) WithCookie(cookie string) *Client {
	if c == nil {
		return nil
	}
	clone := *c
	clone.cookie = strings.TrimSpace(cookie)
	return &clone
}

func (c *Client) Search(ctx context.Context, query string) ([]domain.Movie, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("JavDB search query is required")
	}
	target, err := c.resolve("/search?f=all&q=" + url.QueryEscape(query))
	if err != nil {
		return nil, err
	}
	doc, err := c.getDocument(ctx, target, "javdb_search", true)
	if err != nil {
		return nil, err
	}
	return parseMovieList(doc, c.baseURL), nil
}

func (c *Client) Ranking(ctx context.Context, kind string, page int) ([]domain.Movie, error) {
	if page <= 0 {
		page = 1
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	switch kind {
	case "", "movies", "censored", "uncensored", "western", "fc2":
	default:
		return nil, errors.New("unsupported JavDB ranking kind")
	}
	query := url.Values{"p": []string{strconv.Itoa(page)}}
	if kind != "" && kind != "movies" {
		query.Set("t", kind)
	}
	target, err := c.resolve("/rankings/movies?" + query.Encode())
	if err != nil {
		return nil, err
	}
	doc, err := c.getDocument(ctx, target, "javdb_ranking", false)
	if err != nil {
		return nil, err
	}
	return parseMovieList(doc, c.baseURL), nil
}

// RankingBySpec fetches one supplemental JavDB ranking page. Public lists stay
// anonymous so routine browsing does not expose the user's session cookie; only
// Top250 attaches the configured cookie.
func (c *Client) RankingBySpec(ctx context.Context, spec RankingSpec) ([]domain.Movie, error) {
	page := spec.Page
	if page <= 0 {
		page = 1
	}
	category := strings.ToLower(strings.TrimSpace(spec.Category))
	period := strings.ToLower(strings.TrimSpace(spec.Period))
	if period == "" {
		period = "daily"
	}
	var path string
	sendCookie := false
	switch category {
	case "censored", "uncensored":
		switch period {
		case "daily", "weekly", "monthly":
		default:
			return nil, errors.New("unsupported JavDB ranking period")
		}
		query := url.Values{"p": []string{period}, "t": []string{category}}
		if page > 1 {
			query.Set("page", strconv.Itoa(page))
		}
		path = "/rankings/movies?" + query.Encode()
	case "playback":
		switch period {
		case "daily", "weekly", "monthly":
		default:
			return nil, errors.New("unsupported JavDB ranking period")
		}
		query := url.Values{"p": []string{period}}
		if page > 1 {
			query.Set("page", strconv.Itoa(page))
		}
		path = "/rankings/playback?" + query.Encode()
	case "top250":
		sendCookie = true
		query := url.Values{}
		year := strings.TrimSpace(spec.Year)
		if year != "" && !strings.EqualFold(year, "all") {
			query.Set("t", "y"+year)
		}
		if page > 1 {
			query.Set("page", strconv.Itoa(page))
		}
		path = "/rankings/top"
		if encoded := query.Encode(); encoded != "" {
			path += "?" + encoded
		}
	default:
		return nil, errors.New("unsupported JavDB ranking category")
	}
	target, err := c.resolve(path)
	if err != nil {
		return nil, err
	}
	doc, err := c.getDocument(ctx, target, "javdb_ranking", sendCookie)
	if err != nil {
		return nil, err
	}
	return parseMovieList(doc, c.baseURL), nil
}

func (c *Client) Detail(ctx context.Context, idOrURL string) (*domain.Movie, error) {
	target, err := c.detailURL(idOrURL)
	if err != nil {
		return nil, err
	}
	doc, err := c.getDocument(ctx, target, "javdb_detail", true)
	if err != nil {
		return nil, err
	}
	movie := parseDetail(doc, target)
	if movie.NormalizedCode == "" && movie.Title == "" {
		return nil, errors.New("JavDB detail page has no recognizable title or code")
	}
	if movie.NormalizedCode != "" {
		movie.ExternalID = externalIDFromURL(target)
	}
	return movie, nil
}

func (c *Client) Magnets(ctx context.Context, idOrURL string) ([]string, error) {
	items, err := c.MagnetsDetailed(ctx, idOrURL)
	if err != nil {
		return nil, err
	}
	magnets := make([]string, 0, len(items))
	for _, item := range items {
		magnets = append(magnets, item.URI)
	}
	return magnets, nil
}

// MagnetsDetailed fetches magnet entries from a movie detail page without
// sending the user's cookie (public titles expose magnets anonymously).
func (c *Client) MagnetsDetailed(ctx context.Context, idOrURL string) ([]domain.RemoteMagnet, error) {
	target, err := c.detailURL(idOrURL)
	if err != nil {
		return nil, err
	}
	doc, err := c.getDocument(ctx, target, "javdb_magnets", false)
	if err != nil {
		return nil, err
	}
	return parseMagnets(doc), nil
}

// CheckSession verifies that the configured cookie can open an authenticated
// JavDB profile page without redirecting to login.
func (c *Client) CheckSession(ctx context.Context) (bool, error) {
	if strings.TrimSpace(c.cookie) == "" {
		return false, nil
	}
	target, err := c.resolve("/users/profile")
	if err != nil {
		return false, err
	}
	_, err = c.getDocument(ctx, target, "javdb_session_check", true)
	if err != nil {
		var fetchErr *fetch.Error
		if errors.As(err, &fetchErr) && (fetchErr.Kind == fetch.LoginRequired || fetchErr.Kind == fetch.Unauthorized) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// PingPublic performs one lightweight anonymous GET to verify network reachability.
func (c *Client) PingPublic(ctx context.Context) error {
	target, err := c.resolve("/rankings/movies?p=daily&t=censored")
	if err != nil {
		return err
	}
	_, err = c.getDocument(ctx, target, "javdb_public_check", false)
	return err
}

func (c *Client) detailURL(idOrURL string) (string, error) {
	idOrURL = strings.TrimSpace(idOrURL)
	if idOrURL == "" {
		return "", errors.New("JavDB identifier is required")
	}
	if parsed, err := url.Parse(idOrURL); err == nil && parsed.IsAbs() {
		if !sameHost(parsed.Hostname(), c.hostname()) {
			return "", errors.New("JavDB detail URL must use the configured host")
		}
		return parsed.String(), nil
	}
	if strings.HasPrefix(idOrURL, "/") {
		return c.resolve(idOrURL)
	}
	return c.resolve("/v/" + url.PathEscape(idOrURL))
}

func (c *Client) resolve(path string) (string, error) {
	if c == nil || c.baseURL == "" {
		return "", errors.New("JavDB base URL is not configured")
	}
	base, err := url.Parse(c.baseURL)
	if err != nil {
		return "", errors.New("JavDB base URL is invalid")
	}
	reference, err := url.Parse(path)
	if err != nil {
		return "", errors.New("JavDB path is invalid")
	}
	return base.ResolveReference(reference).String(), nil
}

func (c *Client) hostname() string {
	parsed, _ := url.Parse(c.baseURL)
	return parsed.Hostname()
}

func sameHost(left, right string) bool {
	return strings.EqualFold(strings.TrimPrefix(left, "www."), strings.TrimPrefix(right, "www."))
}

func (c *Client) getDocument(ctx context.Context, target, purpose string, sendCookie bool) (*goquery.Document, error) {
	if c == nil || c.fetcher == nil {
		return nil, errors.New("JavDB fetcher is unavailable")
	}
	headers := map[string]string{
		"User-Agent":      DefaultUserAgent,
		"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"Accept-Language": "zh-CN,zh;q=0.9,en;q=0.8",
		"Referer":         c.baseURL + "/",
	}
	if sendCookie && strings.TrimSpace(c.cookie) != "" {
		headers["Cookie"] = c.cookie
	}
	response, err := c.fetcher.Get(ctx, fetch.Request{
		SourceID: SourceID, URL: target, Headers: headers, Purpose: purpose,
		NoCache: sendCookie && strings.TrimSpace(c.cookie) != "",
	})
	if err != nil {
		return nil, err
	}
	if response == nil {
		return nil, &fetch.Error{Kind: fetch.ParseError, Message: "empty JavDB response"}
	}
	if response.Kind != "" && response.Kind != fetch.OK {
		return nil, &fetch.Error{Kind: response.Kind, Status: response.Status, Message: "JavDB rejected the request"}
	}
	if response.Status != http.StatusOK {
		return nil, &fetch.Error{Kind: fetch.ParseError, Status: response.Status, Message: "unexpected JavDB status"}
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(string(response.Body)))
	if err != nil {
		return nil, &fetch.Error{Kind: fetch.ParseError, Message: "invalid JavDB HTML"}
	}
	return doc, nil
}

func parseMovieList(doc *goquery.Document, baseURL string) []domain.Movie {
	var movies []domain.Movie
	seen := map[string]bool{}
	doc.Find(".movie-list .item, .movie-list .item a, .grid .item").Each(func(_ int, item *goquery.Selection) {
		link := item
		if !item.Is("a") {
			link = item.Find("a").First()
		}
		href, _ := link.Attr("href")
		title := strings.TrimSpace(item.Find(".video-title").First().Text())
		if title == "" {
			title = strings.TrimSpace(link.AttrOr("title", ""))
		}
		meta := strings.TrimSpace(item.Find(".meta").First().Text())
		code := firstCode(title + " " + meta)
		cover := imageSource(item.Find("img").First())
		externalID := externalIDFromURL(href)
		key := code + "\x00" + externalID
		if key == "\x00" || seen[key] {
			return
		}
		seen[key] = true
		scoreText := strings.TrimSpace(item.Find(".score .value").First().Text())
		if scoreText == "" {
			scoreText = strings.TrimSpace(item.Find(".score").First().Text())
		}
		rating, ratingCount := parseRating(scoreText)
		releaseDate := extractDateFromText(meta)
		authorship := map[string]string{
			"title":     SourceID,
			"cover_url": SourceID,
		}
		if releaseDate != "" {
			authorship["release_date"] = SourceID
		}
		if rating > 0 {
			authorship["rating"] = SourceID
		}
		movie := domain.Movie{
			ExternalID:     externalID,
			SourceID:       SourceID,
			URL:            absoluteURL(baseURL, href),
			NormalizedCode: code,
			Title:          title,
			ReleaseDate:    releaseDate,
			Rating:         rating,
			RatingCount:    ratingCount,
			CoverURL:       cover,
			Metadata: map[string]any{
				"field_authorship": authorship,
			},
		}
		if movie.Title == "" {
			movie.Title = code
		}
		movies = append(movies, movie)
	})
	return movies
}

func parseMagnets(doc *goquery.Document) []domain.RemoteMagnet {
	var magnets []domain.RemoteMagnet
	seen := map[string]bool{}
	add := func(item domain.RemoteMagnet) {
		item.URI = strings.TrimSpace(item.URI)
		if item.URI == "" {
			return
		}
		if parsed, err := momo.ParseMagnet(item.URI); err == nil {
			if item.Hash == "" {
				item.Hash = parsed.Infohash
			}
			if item.Name == "" {
				item.Name = parsed.Display
			}
		}
		key := strings.ToLower(strings.TrimSpace(item.Hash))
		if key == "" {
			key = item.URI
		}
		if seen[key] {
			return
		}
		seen[key] = true
		magnets = append(magnets, item)
	}

	doc.Find("#magnets-content .item, .magnet-links .item").Each(func(_ int, item *goquery.Selection) {
		link := item.Find("a[href^='magnet:']").First()
		href, _ := link.Attr("href")
		href = strings.TrimSpace(href)
		if href == "" {
			return
		}
		name := strings.TrimSpace(item.Find(".name").First().Text())
		if name == "" {
			name = strings.TrimSpace(link.Text())
		}
		metaText := strings.TrimSpace(item.Find(".meta").First().Text())
		var sizeBytes int64
		sizeText := ""
		if match := sizeTokenRE.FindStringSubmatch(metaText); len(match) >= 2 {
			sizeText = strings.ReplaceAll(strings.TrimSpace(match[0]), " ", "")
			sizeBytes, _ = momo.ParseSize(match[0])
		} else if metaText != "" {
			sizeBytes, _ = momo.ParseSize(metaText)
			sizeText = metaText
		}
		tagsText := strings.ToUpper(strings.TrimSpace(item.Find(".tags").Text() + " " + name))
		hd := strings.Contains(tagsText, "高清") || strings.Contains(tagsText, "HD") ||
			strings.Contains(tagsText, "1080") || strings.Contains(tagsText, "4K") ||
			strings.Contains(tagsText, "2160")
		subtitle := strings.Contains(tagsText, "字幕") || strings.Contains(tagsText, "中字") ||
			strings.Contains(tagsText, "CNSUB")
		publishedAt := strings.TrimSpace(item.Find(".time").First().Text())
		add(domain.RemoteMagnet{
			URI:         href,
			Name:        name,
			SizeText:    sizeText,
			SizeBytes:   sizeBytes,
			HD:          hd,
			Subtitle:    subtitle,
			PublishedAt: publishedAt,
		})
	})

	doc.Find("a[href^='magnet:']").Each(func(_ int, selection *goquery.Selection) {
		href, _ := selection.Attr("href")
		add(domain.RemoteMagnet{URI: href})
	})
	return magnets
}

func parseDetail(doc *goquery.Document, pageURL string) *domain.Movie {
	movie := &domain.Movie{
		SourceID: SourceID,
		URL:      pageURL,
		Metadata: map[string]any{
			"field_authorship": map[string]string{},
		},
	}
	title := strings.TrimSpace(doc.Find("h2.title strong.current-title, .current-title").First().Text())
	if title == "" {
		title = strings.TrimSpace(doc.Find("h2.title").First().Text())
	}
	movie.Title = title
	panelText := strings.TrimSpace(doc.Find(".movie-panel-info, .panel.movie-panel-info").First().Text())
	movie.NormalizedCode = firstCode(title + " " + panelText)
	movie.Description = strings.TrimSpace(doc.Find(".movie-description, .description").First().Text())
	movie.CoverURL = imageSource(doc.Find(".column-video-cover img, .video-cover img").First())
	if movie.CoverURL == "" {
		movie.CoverURL = imageSource(doc.Find("img.video-cover").First())
	}
	movie.ReleaseDate = normalizeDate(panelValue(doc, "Released Date", "發行日期", "发行日期", "Release Date"))
	movie.Maker = panelValue(doc, "Maker", "片商", "製作商", "制作商")
	movie.Publisher = panelValue(doc, "Publisher", "發行商", "发行商")
	movie.Series = panelValue(doc, "Series", "系列")
	movie.DurationMinutes = parseMinutes(panelValue(doc, "Length", "長度", "长度", "Duration"))
	movie.Rating, movie.RatingCount = parseRating(panelValue(doc, "Rating", "評分", "评分"))
	movie.Tags = uniqueTexts(doc.Find(".movie-tags a, .tags a"))
	movie.Performers = performerList(doc)
	if images := previewImages(doc, pageURL); len(images) > 0 {
		movie.Metadata["screenshots"] = images
	}
	if trailer := previewTrailer(doc, pageURL); trailer != "" {
		movie.Metadata["trailer_url"] = trailer
	}
	authorship := map[string]string{}
	for field, value := range map[string]string{
		"title":        movie.Title,
		"description":  movie.Description,
		"cover_url":    movie.CoverURL,
		"release_date": movie.ReleaseDate,
		"maker":        movie.Maker,
		"publisher":    movie.Publisher,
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

func previewImages(doc *goquery.Document, pageURL string) []string {
	seen := map[string]bool{}
	images := make([]string, 0, 8)
	doc.Find(".preview-images a.tile-item, .movie-preview a.tile-item, .preview-images a[data-fancybox]").Each(func(_ int, item *goquery.Selection) {
		raw := strings.TrimSpace(item.AttrOr("href", ""))
		if raw == "" {
			raw = imageSource(item)
		}
		resolved := absoluteURL(pageURL, raw)
		lower := strings.ToLower(resolved)
		if resolved == "" ||
			(!strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://")) ||
			!looksLikeImage(resolved) ||
			seen[imageKey(resolved)] {
			return
		}
		seen[imageKey(resolved)] = true
		images = append(images, resolved)
	})
	return images
}

func imageKey(raw string) string {
	if index := strings.IndexAny(raw, "?#"); index >= 0 {
		return raw[:index]
	}
	return raw
}

func looksLikeImage(raw string) bool {
	raw = strings.ToLower(raw)
	if index := strings.IndexAny(raw, "?#"); index >= 0 {
		raw = raw[:index]
	}
	for _, suffix := range []string{".jpg", ".jpeg", ".png", ".webp", ".avif"} {
		if strings.HasSuffix(raw, suffix) {
			return true
		}
	}
	return false
}

func previewTrailer(doc *goquery.Document, pageURL string) string {
	var result string
	doc.Find("video[src], video source[src], a[href]").EachWithBreak(func(_ int, item *goquery.Selection) bool {
		raw := strings.TrimSpace(item.AttrOr("src", ""))
		if raw == "" {
			raw = strings.TrimSpace(item.AttrOr("href", ""))
		}
		lower := strings.ToLower(raw)
		if !looksLikeVideo(lower) {
			return true
		}
		result = absoluteURL(pageURL, raw)
		return result == ""
	})
	return result
}

func looksLikeVideo(raw string) bool {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if index := strings.IndexAny(raw, "?#"); index >= 0 {
		raw = raw[:index]
	}
	return strings.HasSuffix(raw, ".mp4") || strings.HasSuffix(raw, ".m3u8") || strings.HasSuffix(raw, ".webm")
}

func panelValue(doc *goquery.Document, labels ...string) string {
	wanted := make(map[string]bool, len(labels))
	for _, label := range labels {
		wanted[strings.ToLower(strings.TrimSpace(label))] = true
	}
	var found string
	doc.Find(".movie-panel-info .panel-block, .panel-block").EachWithBreak(func(_ int, block *goquery.Selection) bool {
		label := strings.TrimSpace(block.Find("strong").First().Text())
		label = strings.TrimSuffix(label, ":")
		if !wanted[strings.ToLower(label)] {
			return true
		}
		found = strings.TrimSpace(block.Find(".value").First().Text())
		return found == ""
	})
	return found
}

func performerList(doc *goquery.Document) []domain.Performer {
	var performers []domain.Performer
	doc.Find(".panel-block").Each(func(_ int, block *goquery.Selection) {
		label := strings.ToLower(strings.TrimSpace(block.Find("strong").First().Text()))
		if !strings.Contains(label, "actor") && !strings.Contains(label, "演員") && !strings.Contains(label, "演员") {
			return
		}
		block.Find(".value a").Each(func(_ int, actor *goquery.Selection) {
			name := strings.TrimSpace(actor.Text())
			if name != "" {
				performers = append(performers, domain.Performer{Name: name})
			}
		})
	})
	return performers
}

func uniqueTexts(selection *goquery.Selection) []string {
	seen := map[string]bool{}
	var out []string
	selection.Each(func(_ int, item *goquery.Selection) {
		value := strings.TrimSpace(item.Text())
		if value != "" && !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	})
	return out
}

func firstCode(value string) string {
	codes := match.ExtractCodes(value)
	if len(codes) == 0 {
		return ""
	}
	return match.NormalizeCode(codes[0])
}

func imageSource(selection *goquery.Selection) string {
	if selection.Length() == 0 {
		return ""
	}
	for _, attribute := range []string{"data-src", "data-original", "src"} {
		if value, ok := selection.Attr(attribute); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func externalIDFromURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	path := strings.Trim(parsed.Path, "/")
	parts := strings.Split(path, "/")
	if len(parts) >= 2 && (parts[0] == "v" || parts[0] == "video") {
		return parts[1]
	}
	return ""
}

func absoluteURL(baseURL, raw string) string {
	base, err := url.Parse(baseURL)
	if err != nil {
		return raw
	}
	reference, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return base.ResolveReference(reference).String()
}

func normalizeDate(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 10 && value[4] == '-' && value[7] == '-' {
		return value[:10]
	}
	for _, layout := range []string{"2006/01/02", "2006.01.02", "02/01/2006"} {
		if parsed, err := timeParse(layout, value); err == nil {
			return parsed
		}
	}
	return ""
}

func timeParse(layout, value string) (string, error) {
	// Kept tiny to avoid a broad date dependency; JavDB normally emits ISO-like
	// dates, and the fallback is intentionally conservative.
	if len(value) < len(layout) {
		return "", fmt.Errorf("short date")
	}
	replacer := strings.NewReplacer("/", "-", ".", "-")
	value = replacer.Replace(value)
	if len(value) >= 10 {
		return value[:10], nil
	}
	return "", fmt.Errorf("short date")
}

func parseMinutes(value string) int {
	fields := strings.FieldsFunc(value, func(r rune) bool { return r < '0' || r > '9' })
	for _, field := range fields {
		number, err := strconv.Atoi(field)
		if err == nil && number > 0 {
			return number
		}
	}
	return 0
}

func extractDateFromText(value string) string {
	match := isoDateRE.FindStringSubmatch(value)
	if len(match) != 4 {
		return ""
	}
	return match[1] + "-" + match[2] + "-" + match[3]
}

func parseRating(value string) (float64, int) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, 0
	}
	loc := floatNumberRE.FindStringIndex(value)
	if loc == nil {
		return 0, 0
	}
	score, _ := strconv.ParseFloat(value[loc[0]:loc[1]], 64)
	count := parseMinutes(value[loc[1]:])
	return score, count
}
