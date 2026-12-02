package sehuatang

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
	"mgb-light/internal/match"
	"mgb-light/internal/torrentmeta"
)

const (
	SourceID       = "sehuatang"
	DefaultListURL = "/forum.php?mod=forumdisplay&fid=103&page=1"
	DefaultForumID = "103"

	maxTorrentBytes = 5 << 20
	maxListPages    = 20
)

type Forum struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

var forums = []Forum{
	{ID: "36", Name: "亚洲无码"},
	{ID: "37", Name: "亚洲有码"},
	{ID: "38", Name: "欧美无码"},
	{ID: "39", Name: "动漫原创"},
	{ID: "103", Name: "高清中文字幕"},
	{ID: "104", Name: "素人有码"},
	{ID: "106", Name: "每日合集"},
	{ID: "107", Name: "三级写真"},
	{ID: "151", Name: "4K原版"},
	{ID: "152", Name: "韩国主播"},
	{ID: "160", Name: "VR视频"},
}

type Fetcher interface {
	Get(ctx context.Context, req fetch.Request) (*fetch.Response, error)
}

type SyncProgress struct {
	Stage        string
	Page         int
	ThreadsDone  int
	ThreadsTotal int
}

type Client struct {
	fetcher  Fetcher
	baseURL  string
	cookie   string
	listURL  string
	maxPages int
	progress func(SyncProgress)
}

type ThreadSummary struct {
	ExternalID  string   `json:"external_id"`
	URL         string   `json:"url,omitempty"`
	Title       string   `json:"title,omitempty"`
	Author      string   `json:"author,omitempty"`
	PublishedAt string   `json:"published_at,omitempty"`
	Warnings    []string `json:"parse_warnings,omitempty"`
}

type ListPage struct {
	Threads []ThreadSummary `json:"threads"`
	NextURL string          `json:"-"`
}

type ParsedPost struct {
	Post           domain.ContentPost `json:"post"`
	Code           string             `json:"code,omitempty"`
	AmbiguousCodes []string           `json:"ambiguous_codes,omitempty"`
	Resources      []domain.Resource  `json:"resources"`
	ParseWarnings  []string           `json:"parse_warnings,omitempty"`
}

type SyncResult struct {
	ListURL string       `json:"list_url"`
	Page    ListPage     `json:"page"`
	Posts   []ParsedPost `json:"posts"`
}

func New(fetcher Fetcher, baseURL, cookie string) *Client {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/"
	return &Client{
		fetcher: fetcher,
		baseURL: baseURL,
		cookie:  strings.TrimSpace(cookie),
		listURL: DefaultListURL,
	}
}

func NewFromFixture(fixture *Fixture) *Client {
	client := New(fixture.Fetcher(), fixture.BaseURL(), "")
	if listURL, err := fixture.RoleURL("list"); err == nil {
		client.listURL = listURL
	}
	return client
}

func (c *Client) SyncOnce(ctx context.Context) (*SyncResult, error) {
	listURL, err := c.resolveURL(c.listURL)
	if err != nil {
		return nil, errors.New("invalid SeHuaTang list URL")
	}
	return c.SyncOnceURL(ctx, listURL)
}

func (c *Client) WithMaxPages(limit int) *Client {
	if c == nil {
		return nil
	}
	clone := *c
	if limit <= 0 || limit > maxListPages {
		limit = maxListPages
	}
	clone.maxPages = limit
	return &clone
}

func (c *Client) WithForum(forumID string) *Client {
	if c == nil {
		return nil
	}
	clone := *c
	if listURL, err := ForumListURL(forumID); err == nil {
		clone.listURL = listURL
	}
	return &clone
}

func (c *Client) WithProgress(progress func(SyncProgress)) *Client {
	if c == nil {
		return nil
	}
	clone := *c
	clone.progress = progress
	return &clone
}

func (c *Client) SyncOnceURL(ctx context.Context, listURL string) (*SyncResult, error) {
	if c == nil || c.fetcher == nil {
		return nil, errors.New("SeHuaTang fetcher is unavailable")
	}
	currentURL, err := c.resolveURL(listURL)
	if err != nil {
		return nil, errors.New("invalid SeHuaTang list URL")
	}
	result := &SyncResult{ListURL: currentURL, Posts: []ParsedPost{}}
	seenPages := make(map[string]bool)
	seenThreads := make(map[string]bool)
	type pendingThread struct {
		summary ThreadSummary
		forumID string
	}
	pending := make([]pendingThread, 0)
	for pageIndex := 0; currentURL != ""; pageIndex++ {
		maxPages := c.maxPages
		if maxPages <= 0 {
			maxPages = maxListPages
		}
		if pageIndex >= maxPages {
			result.Page.NextURL = ""
			break
		}
		if seenPages[currentURL] {
			break
		}
		seenPages[currentURL] = true
		c.report(SyncProgress{Stage: "list", Page: pageIndex + 1})

		response, err := c.fetcher.Get(ctx, fetch.Request{
			SourceID: SourceID, URL: currentURL, Headers: c.headers(), Purpose: "sehuatang_list",
		})
		doc, err := validateHTMLResponse(response, err)
		if err != nil {
			return nil, err
		}
		page, err := parseListDocument(doc, c.baseURL)
		if err != nil {
			return nil, err
		}
		forumID := forumIDFromListURL(currentURL)
		for _, thread := range page.Threads {
			if seenThreads[thread.ExternalID] {
				continue
			}
			seenThreads[thread.ExternalID] = true
			result.Page.Threads = append(result.Page.Threads, thread)
			pending = append(pending, pendingThread{summary: thread, forumID: forumID})
		}
		result.Page.NextURL = page.NextURL
		if page.NextURL == "" {
			break
		}
		nextURL, err := c.resolveURL(page.NextURL)
		if err != nil {
			return nil, errors.New("invalid SeHuaTang pagination URL")
		}
		if seenPages[nextURL] {
			result.Page.NextURL = ""
			break
		}
		currentURL = nextURL
	}
	result.Page.NextURL = ""
	for index, thread := range pending {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c.report(SyncProgress{
			Stage: "thread", ThreadsDone: index, ThreadsTotal: len(pending),
		})
		parsed, err := c.fetchThread(ctx, thread.summary)
		if err != nil {
			return nil, err
		}
		if parsed.Post.ForumID == "" {
			parsed.Post.ForumID = thread.forumID
		}
		result.Posts = append(result.Posts, parsed)
		if index+1 == len(pending) {
			c.report(SyncProgress{
				Stage: "thread", ThreadsDone: index + 1, ThreadsTotal: len(pending),
			})
		}
	}
	return result, nil
}

func (c *Client) report(progress SyncProgress) {
	if c != nil && c.progress != nil {
		c.progress(progress)
	}
}

func Forums() []Forum {
	out := make([]Forum, len(forums))
	copy(out, forums)
	return out
}

func ForumByID(forumID string) (Forum, bool) {
	forumID = strings.TrimSpace(forumID)
	for _, forum := range forums {
		if forum.ID == forumID {
			return forum, true
		}
	}
	return Forum{}, false
}

func ForumName(forumID string) string {
	if forum, ok := ForumByID(forumID); ok {
		return forum.Name
	}
	return "fid=" + strings.TrimSpace(forumID)
}

func ForumListURL(forumID string) (string, error) {
	forumID = strings.TrimSpace(forumID)
	if forumID == "" {
		forumID = DefaultForumID
	}
	value, err := strconv.Atoi(forumID)
	if err != nil || value < 1 || value > 99999 {
		return "", errors.New("SeHuaTang forum id must be a positive integer")
	}
	return "/forum.php?mod=forumdisplay&fid=" + forumID + "&page=1", nil
}

func (c *Client) fetchThread(ctx context.Context, summary ThreadSummary) (ParsedPost, error) {
	threadURL, err := c.resolveURL(summary.URL)
	if err != nil {
		return ParsedPost{}, errors.New("invalid SeHuaTang thread URL")
	}
	response, err := c.fetcher.Get(ctx, fetch.Request{
		SourceID: SourceID, URL: threadURL, Headers: c.headers(), Purpose: "sehuatang_thread",
	})
	doc, err := validateHTMLResponse(response, err)
	if err != nil {
		return ParsedPost{}, err
	}
	parsed, attachments, err := parseDetailDocument(doc, threadURL, c.baseURL)
	if err != nil {
		return ParsedPost{}, err
	}
	parsed.Post.ExternalID = summary.ExternalID
	parsed.Post.URL = threadURL
	parsed.Post.SourceID = SourceID
	for _, attachment := range attachments {
		resource, warnings, err := c.fetchTorrentAttachment(ctx, attachment, parsed.Post)
		if err != nil {
			return ParsedPost{}, err
		}
		parsed.ParseWarnings = append(parsed.ParseWarnings, warnings...)
		if resource != nil {
			parsed.Resources = append(parsed.Resources, *resource)
		}
	}
	parsed.Resources = dedupeResources(parsed.Resources)
	codes := postCodes(parsed.Post.Title, parsed.Post.BodyText, parsed.Resources)
	switch len(codes) {
	case 0:
		parsed.ParseWarnings = append(parsed.ParseWarnings, "no_code")
	case 1:
		parsed.Code = codes[0]
	default:
		parsed.AmbiguousCodes = codes
		parsed.ParseWarnings = append(parsed.ParseWarnings, "ambiguous_codes")
	}
	if len(parsed.Resources) == 0 {
		parsed.ParseWarnings = append(parsed.ParseWarnings, "missing_resource")
	}
	parsed.ParseWarnings = uniqueWarnings(parsed.ParseWarnings)
	parsed.Post.ParseWarnings = parsed.ParseWarnings
	parsed.Post.ContentHash = contentHash(parsed.Post, parsed.Resources)
	return parsed, nil
}

func validateHTMLResponse(response *fetch.Response, err error) (*goquery.Document, error) {
	if err != nil {
		return nil, err
	}
	if response == nil {
		return nil, &fetch.Error{Kind: fetch.ParseError, Message: "empty source response"}
	}
	if response.Kind != "" && response.Kind != fetch.OK {
		return nil, &fetch.Error{Kind: response.Kind, Status: response.Status, Message: "source page rejected"}
	}
	if response.Status != http.StatusOK {
		return nil, &fetch.Error{Kind: fetch.ParseError, Status: response.Status, Message: "unexpected source status"}
	}
	if len(bytes.TrimSpace(response.Body)) == 0 {
		return nil, &fetch.Error{Kind: fetch.ParseError, Message: "empty source page"}
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(response.Body))
	if err != nil {
		return nil, &fetch.Error{Kind: fetch.ParseError, Message: "malformed source page"}
	}
	finalURL, _ := url.Parse(response.FinalURL)
	if reason := fetch.DetectChallenge(finalURL, response.Header, response.Body); reason != "" {
		return nil, &fetch.Error{Kind: fetch.Challenge, Status: response.Status, Message: reason}
	}
	if isLoginPage(doc) {
		return nil, &fetch.Error{Kind: fetch.Unauthorized, Status: response.Status, Message: "login required"}
	}
	return doc, nil
}

func isLoginPage(doc *goquery.Document) bool {
	if doc == nil || doc.Find(`form[id^=loginform_]`).Length() == 0 {
		return false
	}
	title := strings.ToLower(cleanText(doc.Find("title").First().Text()))
	return doc.Find("#main_message").Length() > 0 ||
		strings.HasPrefix(title, "登录")
}

func ParseList(body []byte, baseURL string) (ListPage, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return ListPage{}, err
	}
	return parseListDocument(doc, baseURL)
}

func parseListDocument(doc *goquery.Document, baseURL string) (ListPage, error) {
	var page ListPage
	positions := make(map[string]int)
	doc.Find("tbody[id^=normalthread_]").Each(func(_ int, row *goquery.Selection) {
		titleAnchor := row.Find("a.s.xst").First()
		href := strings.TrimSpace(titleAnchor.AttrOr("href", ""))
		externalID := threadIDFromHref(href)
		if externalID == "" {
			externalID = threadIDFromRowID(row.AttrOr("id", ""))
		}
		if externalID == "" {
			return
		}
		thread := ThreadSummary{
			ExternalID:  externalID,
			Title:       cleanText(titleAnchor.Text()),
			Author:      cleanText(row.Find(".by cite a").First().Text()),
			PublishedAt: strings.TrimSpace(row.Find(".by em span[title]").First().AttrOr("title", "")),
		}
		if href != "" {
			thread.URL = resolveURLValue(baseURL, href)
		}
		if thread.Title == "" {
			thread.Warnings = append(thread.Warnings, "missing_title")
		}
		if thread.Author == "" {
			thread.Warnings = append(thread.Warnings, "missing_author")
		}
		if thread.PublishedAt == "" {
			thread.Warnings = append(thread.Warnings, "missing_published_at")
		}
		if thread.URL == "" {
			thread.Warnings = append(thread.Warnings, "missing_url")
		}
		if index, exists := positions[externalID]; exists {
			mergeThreadSummary(&page.Threads[index], thread)
			return
		}
		positions[externalID] = len(page.Threads)
		page.Threads = append(page.Threads, thread)
	})
	if len(page.Threads) == 0 {
		return ListPage{}, &fetch.Error{Kind: fetch.ParseError, Message: "no thread rows found"}
	}
	if next := doc.Find(".pg a.nxt").First(); next.Length() > 0 {
		page.NextURL = resolveURLValue(baseURL, next.AttrOr("href", ""))
	}
	return page, nil
}

func mergeThreadSummary(destination *ThreadSummary, source ThreadSummary) {
	if destination.Title == "" {
		destination.Title = source.Title
	}
	if destination.Author == "" {
		destination.Author = source.Author
	}
	if destination.PublishedAt == "" {
		destination.PublishedAt = source.PublishedAt
	}
	if destination.URL == "" {
		destination.URL = source.URL
	}
	destination.Warnings = uniqueWarnings(append(destination.Warnings, source.Warnings...))
}

func (c *Client) fetchTorrentAttachment(ctx context.Context, ref attachmentRef, post domain.ContentPost) (*domain.Resource, []string, error) {
	response, err := c.fetcher.Get(ctx, fetch.Request{
		SourceID: SourceID, URL: ref.URL, Headers: c.headers(), Purpose: "sehuatang_attachment",
	})
	if err != nil {
		var fetchErr *fetch.Error
		if errors.As(err, &fetchErr) {
			switch fetchErr.Kind {
			case fetch.Unauthorized, fetch.Challenge, fetch.RateLimited:
				return nil, nil, fetchErr
			}
		}
		return nil, []string{"attachment_fetch_failed"}, nil
	}
	if response == nil {
		return nil, []string{"attachment_fetch_failed"}, nil
	}
	if response.Kind != "" && response.Kind != fetch.OK {
		switch response.Kind {
		case fetch.Unauthorized, fetch.Challenge, fetch.RateLimited:
			return nil, nil, &fetch.Error{Kind: response.Kind, Status: response.Status, Message: "attachment requires a valid source session"}
		}
		return nil, []string{"attachment_fetch_failed"}, nil
	}
	if response.Status != http.StatusOK {
		return nil, []string{"attachment_fetch_failed"}, nil
	}
	if len(response.Body) == 0 {
		return nil, []string{"attachment_empty"}, nil
	}
	if len(response.Body) > maxTorrentBytes {
		return nil, []string{"attachment_too_large"}, nil
	}
	infohash, err := torrentmeta.InfoHash(response.Body)
	if err != nil {
		return nil, []string{"attachment_invalid_torrent"}, nil
	}
	sum := sha1.Sum(response.Body)
	mimeType := response.Header.Get("Content-Type")
	if mimeType == "" {
		mimeType = "application/x-bittorrent"
	}
	data := append([]byte(nil), response.Body...)
	resource := &domain.Resource{
		SourceID: SourceID, AssetType: "torrent_file", URI: ref.URL,
		URIHash: domain.HashName(ref.URL), Infohash: infohash,
		TorrentSHA1: hex.EncodeToString(sum[:]), Name: ref.Name,
		SizeBytes: int64(len(data)), PublishedAt: post.PublishedAt,
		Attachment: ref.Name, BodyText: post.BodyText,
		Payload: &domain.TorrentPayload{
			FileName: ref.Name, MIMEType: mimeType, Size: int64(len(data)),
			SHA256: domain.HashName(string(data)), Data: data,
		},
	}
	return resource, nil, nil
}

type attachmentRef struct {
	Name string
	URL  string
}

func parseDetailDocument(doc *goquery.Document, threadURL, baseURL string) (ParsedPost, []attachmentRef, error) {
	first := doc.Find("#postlist > div[id^=post_]").First()
	if first.Length() == 0 {
		return ParsedPost{}, nil, &fetch.Error{Kind: fetch.ParseError, Message: "thread body not found"}
	}
	post := domain.ContentPost{SourceID: SourceID, URL: threadURL}
	post.Title = cleanText(doc.Find("#thread_subject").First().Text())
	if post.Title == "" {
		post.ParseWarnings = append(post.ParseWarnings, "missing_title")
	}
	post.Author = cleanText(first.Find(".authi a.xw1").First().Text())
	if post.Author == "" {
		post.ParseWarnings = append(post.ParseWarnings, "missing_author")
	}
	post.PublishedAt = strings.TrimSpace(first.Find("em[id^=authorposton] > span[title]").First().AttrOr("title", ""))
	if post.PublishedAt == "" {
		post.ParseWarnings = append(post.ParseWarnings, "missing_published_at")
	}
	bodySelection := first.Find("td.t_f[id^=postmessage_]").First()
	post.BodyText = cleanText(bodySelection.Text())
	if post.BodyText == "" {
		post.ParseWarnings = append(post.ParseWarnings, "missing_body")
	}
	post.Images = postImages(bodySelection, baseURL)

	var resources []domain.Resource
	bodySelection.Find("div.blockcode > div[id^=code_] > ol > li").Each(func(_ int, item *goquery.Selection) {
		raw := strings.TrimSpace(item.Text())
		lower := strings.ToLower(raw)
		switch {
		case strings.HasPrefix(lower, "magnet:"):
			infohash, err := parseMagnetInfohash(raw)
			if err != nil {
				post.ParseWarnings = append(post.ParseWarnings, "unparsable_magnet")
				return
			}
			resources = append(resources, domain.Resource{
				SourceID: SourceID, AssetType: "magnet", URI: raw,
				URIHash: domain.HashName(raw), Infohash: infohash,
				Name: post.Title, PublishedAt: post.PublishedAt, BodyText: post.BodyText,
			})
		case strings.HasPrefix(lower, "ed2k://"):
			name, size, hash, err := parseED2K(raw)
			if err != nil {
				post.ParseWarnings = append(post.ParseWarnings, "unparsable_ed2k")
				return
			}
			resources = append(resources, domain.Resource{
				SourceID: SourceID, AssetType: "ed2k", URI: raw,
				URIHash: domain.HashName(raw), ED2KHash: hash, Name: name,
				SizeBytes: size, PublishedAt: post.PublishedAt, BodyText: post.BodyText,
			})
		case strings.Contains(lower, "magnet:") || strings.Contains(lower, "ed2k://"):
			post.ParseWarnings = append(post.ParseWarnings, "unparsable_resource_link")
		}
	})

	var attachments []attachmentRef
	first.Find("dl.tattl > dd > p.attnm > a[id^=aid]").Each(func(_ int, anchor *goquery.Selection) {
		name := cleanText(anchor.Text())
		href := strings.TrimSpace(anchor.AttrOr("href", ""))
		attachmentURL := resolveURLValue(baseURL, href)
		if name == "" || attachmentURL == "" {
			post.ParseWarnings = append(post.ParseWarnings, "unparsable_attachment")
			return
		}
		if !strings.HasSuffix(strings.ToLower(name), ".torrent") {
			post.ParseWarnings = append(post.ParseWarnings, "unsupported_attachment")
			return
		}
		attachments = append(attachments, attachmentRef{Name: name, URL: attachmentURL})
	})
	post.BodyText = redactResourceLinks(post.BodyText)
	for index := range resources {
		resources[index].BodyText = post.BodyText
	}
	return ParsedPost{Post: post, Resources: resources, ParseWarnings: post.ParseWarnings}, attachments, nil
}

func postImages(body *goquery.Selection, baseURL string) []string {
	const maximum = 24
	seen := map[string]bool{}
	images := make([]string, 0, 8)
	body.Find("img").EachWithBreak(func(_ int, image *goquery.Selection) bool {
		raw := strings.TrimSpace(image.AttrOr("zoomfile", ""))
		if raw == "" {
			raw = strings.TrimSpace(image.AttrOr("file", ""))
		}
		if raw == "" {
			raw = strings.TrimSpace(image.AttrOr("data-src", ""))
		}
		if raw == "" {
			raw = strings.TrimSpace(image.AttrOr("src", ""))
		}
		resolved := resolveImageURL(baseURL, raw)
		lower := strings.ToLower(resolved)
		if resolved == "" ||
			strings.Contains(lower, "/static/image/smiley/") ||
			strings.Contains(lower, "/static/image/common/") ||
			seen[resolved] {
			return true
		}
		seen[resolved] = true
		images = append(images, resolved)
		return len(images) < maximum
	})
	return images
}

func resolveImageURL(baseRaw, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	base, err := url.Parse(baseRaw)
	if err != nil {
		return ""
	}
	reference, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	resolved := base.ResolveReference(reference)
	if resolved.Scheme != "http" && resolved.Scheme != "https" {
		return ""
	}
	if resolved.Host == "" || resolved.User != nil {
		return ""
	}
	if reference.Host == "" && !reference.IsAbs() {
		return resolveURLValue(baseRaw, raw)
	}
	resolved.Fragment = ""
	return resolved.String()
}

func postCodes(title, body string, resources []domain.Resource) []string {
	parts := []string{title, body}
	for _, resource := range resources {
		if resource.Attachment != "" {
			parts = append(parts, resource.Attachment)
		}
	}
	return uniqueStrings(match.ExtractCodes(strings.Join(parts, "\n")))
}

func contentHash(post domain.ContentPost, resources []domain.Resource) string {
	parts := []string{cleanText(post.Title), cleanText(post.BodyText)}
	for _, resource := range resources {
		parts = append(parts, resource.AssetType, resource.URIHash, resource.Attachment)
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

func dedupeResources(values []domain.Resource) []domain.Resource {
	seen := make(map[string]bool)
	out := make([]domain.Resource, 0, len(values))
	for _, resource := range values {
		key := resource.AssetType + "\x00" + strings.ToLower(strings.TrimSpace(resource.URIHash))
		if key == resource.AssetType+"\x00" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, resource)
	}
	return out
}

var (
	tidQueryPattern = regexp.MustCompile(`(?i)(?:[?&]|^)tid=(\d+)`)
	tidSeedPattern  = regexp.MustCompile(`(?i)thread-(\d+)-`)
	tidRowPattern   = regexp.MustCompile(`^normalthread_(\d+)$`)
	ed2kHashPattern = regexp.MustCompile(`^[0-9a-fA-F]{32}$`)
)

func threadIDFromHref(href string) string {
	if captures := tidQueryPattern.FindStringSubmatch(href); len(captures) == 2 {
		return captures[1]
	}
	if captures := tidSeedPattern.FindStringSubmatch(href); len(captures) == 2 {
		return captures[1]
	}
	return ""
}

func threadIDFromRowID(id string) string {
	if captures := tidRowPattern.FindStringSubmatch(strings.TrimSpace(id)); len(captures) == 2 {
		return captures[1]
	}
	return ""
}

func parseMagnetInfohash(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(parsed.Scheme, "magnet") {
		return "", errors.New("invalid magnet")
	}
	for _, value := range parsed.Query()["xt"] {
		lower := strings.ToLower(strings.TrimSpace(value))
		const prefix = "urn:btih:"
		if !strings.HasPrefix(lower, prefix) {
			continue
		}
		hash := strings.TrimSpace(value[len(prefix):])
		if len(hash) == 40 {
			if _, err := hex.DecodeString(hash); err == nil {
				return strings.ToLower(hash), nil
			}
			continue
		}
		if len(hash) == 32 {
			decoded, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(hash))
			if err == nil && len(decoded) == 20 {
				return hex.EncodeToString(decoded), nil
			}
		}
	}
	return "", errors.New("magnet infohash is unavailable")
}

func parseED2K(raw string) (string, int64, string, error) {
	parts := strings.Split(strings.TrimSpace(raw), "|")
	if len(parts) != 6 || !strings.EqualFold(parts[0], "ed2k://") ||
		!strings.EqualFold(parts[1], "file") || parts[5] != "/" {
		return "", 0, "", errors.New("invalid ED2K shape")
	}
	name := strings.TrimSpace(parts[2])
	if name == "" || strings.ContainsAny(name, "\r\n\x00") {
		return "", 0, "", errors.New("invalid ED2K filename")
	}
	size, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil || size < 0 {
		return "", 0, "", errors.New("invalid ED2K size")
	}
	hash := strings.ToLower(strings.TrimSpace(parts[4]))
	if !ed2kHashPattern.MatchString(hash) {
		return "", 0, "", errors.New("invalid ED2K hash")
	}
	return name, size, hash, nil
}

func (c *Client) headers() map[string]string {
	headers := map[string]string{"User-Agent": "mgbd/0.1 (+local M1)"}
	if c.cookie != "" {
		headers["Cookie"] = c.cookie
	}
	return headers
}

func (c *Client) resolveURL(raw string) (string, error) {
	base, err := url.Parse(c.baseURL)
	if err != nil || base.Scheme == "" || base.Host == "" {
		return "", errors.New("invalid base URL")
	}
	value, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", err
	}
	resolved := base.ResolveReference(value)
	if resolved.Scheme != "http" && resolved.Scheme != "https" {
		return "", errors.New("unsupported URL scheme")
	}
	if !strings.EqualFold(resolved.Host, base.Host) {
		return "", errors.New("cross-host URL rejected")
	}
	resolved.Fragment = ""
	return resolved.String(), nil
}

func resolveURLValue(baseRaw, href string) string {
	href = strings.TrimSpace(href)
	if href == "" {
		return ""
	}
	base, err := url.Parse(baseRaw)
	if err != nil {
		return ""
	}
	relative, err := url.Parse(href)
	if err != nil {
		return ""
	}
	resolved := base.ResolveReference(relative)
	if resolved.Scheme != "http" && resolved.Scheme != "https" {
		return ""
	}
	if base.Host != "" && !strings.EqualFold(resolved.Host, base.Host) {
		return ""
	}
	resolved.Fragment = ""
	return resolved.String()
}

func forumIDFromListURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(parsed.Query().Get("fid"))
}

func cleanText(value string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
}

func uniqueWarnings(values []string) []string {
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

func uniqueStrings(values []string) []string {
	return uniqueWarnings(values)
}

var resourceLinkPattern = regexp.MustCompile(`(?i)(magnet:\?[^\s<>"']+|ed2k://\|file\|[^|\r\n]*\|[^|\r\n]*\|[^|\r\n]*\|/)`)

func redactResourceLinks(value string) string {
	value = resourceLinkPattern.ReplaceAllString(value, "[resource]")
	value = strings.ReplaceAll(value, "[resource] [resource]", "[resource]")
	return cleanText(value)
}
