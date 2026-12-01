package agaghhh

import (
	"bytes"
	"context"
	"errors"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
)

const (
	maxSubtitleListPages         = 20
	subtitleListRequestKind      = "agaghhh_subtitle_list"
	subtitleDetailRequestKind    = "agaghhh_subtitle_detail"
	subtitleAssetType            = "subtitle_file"
	attachmentRequiresLogin      = "attachment_requires_login"
	attachmentSizeMissingWarning = "missing_attachment_size"
)

type SubtitleClient struct {
	fetcher  Fetcher
	baseURL  string
	cookie   string
	listURL  string
	maxPages int
}

type SubtitleThreadSummary struct {
	ExternalID  string   `json:"external_id"`
	URL         string   `json:"url,omitempty"`
	Title       string   `json:"title,omitempty"`
	Author      string   `json:"author,omitempty"`
	PublishedAt string   `json:"published_at,omitempty"`
	Warnings    []string `json:"parse_warnings,omitempty"`
}

type SubtitleListPage struct {
	Threads []SubtitleThreadSummary `json:"threads"`
	NextURL string                  `json:"-"`
}

type SubtitleAttachment struct {
	Name          string `json:"name,omitempty"`
	URL           string `json:"-"`
	SizeBytes     int64  `json:"size_bytes,omitempty"`
	RequiresLogin bool   `json:"-"`
}

type SubtitleParsedPost struct {
	Post           domain.ContentPost   `json:"post"`
	Code           string               `json:"code,omitempty"`
	AmbiguousCodes []string             `json:"ambiguous_codes,omitempty"`
	Resources      []domain.Resource    `json:"resources"`
	Attachments    []SubtitleAttachment `json:"-"`
	ParseWarnings  []string             `json:"parse_warnings,omitempty"`
}

type SubtitleSyncResult struct {
	ListURL string               `json:"list_url"`
	Page    SubtitleListPage     `json:"page"`
	Posts   []SubtitleParsedPost `json:"posts"`
}

func NewSubtitleClient(fetcher Fetcher, baseURL, cookie string) *SubtitleClient {
	return &SubtitleClient{
		fetcher: fetcher, baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/",
		cookie: cookie, listURL: "/",
		maxPages: maxSubtitleListPages,
	}
}

func NewSubtitleFromFixture(fixture *Fixture) *SubtitleClient {
	if fixture == nil {
		return NewSubtitleClient(nil, "", "")
	}
	client := NewSubtitleClient(fixture.Fetcher(), fixture.BaseURL(), "")
	if listURL, err := fixture.RoleURL("subtitle-list"); err == nil {
		client.listURL = listURL
	}
	return client
}

func NewSubtitleClientFromFixture(fixture *Fixture) *SubtitleClient {
	return NewSubtitleFromFixture(fixture)
}

func (c *SubtitleClient) WithListURL(raw string) *SubtitleClient {
	if c == nil {
		return nil
	}
	clone := *c
	clone.listURL = strings.TrimSpace(raw)
	return &clone
}

func (c *SubtitleClient) WithMaxPages(limit int) *SubtitleClient {
	if c == nil {
		return nil
	}
	clone := *c
	if limit <= 0 || limit > maxSubtitleListPages {
		limit = maxSubtitleListPages
	}
	clone.maxPages = limit
	return &clone
}

func (c *SubtitleClient) SyncOnce(ctx context.Context) (*SubtitleSyncResult, error) {
	if c == nil || c.fetcher == nil {
		return nil, errors.New("subtitle fetcher is unavailable")
	}
	listURL, err := resolveSameHostURL(c.baseURL, c.listURL)
	if err != nil {
		return nil, errors.New("invalid subtitle list URL")
	}
	return c.SyncOnceURL(ctx, listURL)
}

func (c *SubtitleClient) SyncOnceURL(ctx context.Context, listURL string) (*SubtitleSyncResult, error) {
	if c == nil || c.fetcher == nil {
		return nil, errors.New("subtitle fetcher is unavailable")
	}
	currentURL, err := resolveSameHostURL(c.baseURL, listURL)
	if err != nil {
		return nil, errors.New("invalid subtitle list URL")
	}
	result := &SubtitleSyncResult{
		ListURL: currentURL,
		Page:    SubtitleListPage{Threads: []SubtitleThreadSummary{}},
		Posts:   []SubtitleParsedPost{},
	}
	seenPages := make(map[string]bool)
	seenPosts := make(map[string]bool)
	for pageIndex := 0; currentURL != ""; pageIndex++ {
		limit := c.maxPages
		if limit <= 0 {
			limit = maxSubtitleListPages
		}
		if pageIndex >= limit {
			return nil, &fetch.Error{Kind: fetch.ParseError, Message: "subtitle pagination limit exceeded"}
		}
		if seenPages[currentURL] {
			break
		}
		seenPages[currentURL] = true

		response, err := c.fetcher.Get(ctx, fetch.Request{
			SourceID: SourceID, URL: currentURL, Headers: requestHeaders(c.cookie),
			Purpose: subtitleListRequestKind,
		})
		doc, err := validateHTMLResponse(response, err)
		if err != nil {
			return nil, err
		}
		page, err := parseSubtitleListDocument(doc, c.baseURL, currentURL)
		if err != nil {
			return nil, err
		}
		for _, summary := range page.Threads {
			if seenPosts[summary.ExternalID] {
				continue
			}
			seenPosts[summary.ExternalID] = true
			result.Page.Threads = append(result.Page.Threads, summary)
			post, err := c.FetchPost(ctx, summary)
			if err != nil {
				return nil, err
			}
			result.Posts = append(result.Posts, post)
		}
		result.Page.NextURL = page.NextURL
		if page.NextURL == "" {
			break
		}
		nextURL, err := resolveSameHostURL(c.baseURL, page.NextURL)
		if err != nil {
			return nil, errors.New("invalid subtitle pagination URL")
		}
		if seenPages[nextURL] {
			result.Page.NextURL = ""
			break
		}
		currentURL = nextURL
	}
	return result, nil
}

func (c *SubtitleClient) FetchPost(ctx context.Context, summary SubtitleThreadSummary) (SubtitleParsedPost, error) {
	if c == nil || c.fetcher == nil {
		return SubtitleParsedPost{}, errors.New("subtitle fetcher is unavailable")
	}
	if strings.TrimSpace(summary.URL) == "" {
		return SubtitleParsedPost{}, &fetch.Error{Kind: fetch.ParseError, Message: "subtitle post URL is unavailable"}
	}
	parsed, err := c.FetchPostURL(ctx, summary.URL)
	if err != nil {
		return SubtitleParsedPost{}, err
	}
	parsed.Post.ExternalID = summary.ExternalID
	return parsed, nil
}

func (c *SubtitleClient) FetchPostURL(ctx context.Context, detailURL string) (SubtitleParsedPost, error) {
	if c == nil || c.fetcher == nil {
		return SubtitleParsedPost{}, errors.New("subtitle fetcher is unavailable")
	}
	resolved, err := resolveSameHostURL(c.baseURL, detailURL)
	if err != nil {
		return SubtitleParsedPost{}, errors.New("invalid subtitle detail URL")
	}
	response, err := c.fetcher.Get(ctx, fetch.Request{
		SourceID: SourceID, URL: resolved, Headers: requestHeaders(c.cookie),
		Purpose: subtitleDetailRequestKind,
	})
	doc, err := validateHTMLResponse(response, err)
	if err != nil {
		return SubtitleParsedPost{}, err
	}
	parsed, err := parseSubtitleDetailDocument(doc, resolved)
	if err != nil {
		return SubtitleParsedPost{}, err
	}
	return finalizeSubtitlePost(parsed), nil
}

func ParseSubtitleList(body []byte, baseURL, listURL string) (SubtitleListPage, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return SubtitleListPage{}, &fetch.Error{Kind: fetch.ParseError, Message: "malformed subtitle list page"}
	}
	return parseSubtitleListDocument(doc, baseURL, listURL)
}

func parseSubtitleListDocument(doc *goquery.Document, baseURL, listURL string) (SubtitleListPage, error) {
	var page SubtitleListPage
	positions := make(map[string]int)
	doc.Find("article.topic-card").Each(func(_ int, card *goquery.Selection) {
		titleAnchor := card.Find("h3 a.resource-title").First()
		href := strings.TrimSpace(titleAnchor.AttrOr("href", ""))
		if href == "" {
			href = strings.TrimSpace(card.Find("a.topic-cover").First().AttrOr("href", ""))
		}
		resourceURL, resourceID, err := canonicalResourceURL(baseURL, href)
		if err != nil || resourceID == "" {
			return
		}
		thread := SubtitleThreadSummary{
			ExternalID:  resourceID,
			URL:         resourceURL,
			Title:       cleanText(titleAnchor.Text()),
			Author:      cleanText(card.Find("p.topic-card-meta > a").First().Text()),
			PublishedAt: cleanText(card.Find("p.topic-card-meta time").First().Text()),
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
		if index, exists := positions[resourceID]; exists {
			mergeSubtitleThreadSummary(&page.Threads[index], thread)
			return
		}
		positions[resourceID] = len(page.Threads)
		page.Threads = append(page.Threads, thread)
	})
	if len(page.Threads) == 0 {
		return SubtitleListPage{}, &fetch.Error{Kind: fetch.ParseError, Message: "no subtitle topic cards found"}
	}
	nextURL, err := nextListPageURL(listURL, doc)
	if err != nil {
		return SubtitleListPage{}, &fetch.Error{Kind: fetch.ParseError, Message: err.Error()}
	}
	page.NextURL = nextURL
	return page, nil
}

func mergeSubtitleThreadSummary(destination *SubtitleThreadSummary, source SubtitleThreadSummary) {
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
	destination.Warnings = mergeWarnings(destination.Warnings, source.Warnings...)
}

func ParseSubtitleDetail(body []byte, detailURL string) (SubtitleParsedPost, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return SubtitleParsedPost{}, &fetch.Error{Kind: fetch.ParseError, Message: "malformed subtitle detail page"}
	}
	var finalURL *url.URL
	if parsed, parseErr := url.Parse(detailURL); parseErr == nil {
		finalURL = parsed
	}
	if reason := fetch.DetectChallenge(finalURL, nil, body); reason != "" {
		return SubtitleParsedPost{}, &fetch.Error{Kind: fetch.Challenge, Message: reason}
	}
	if isLoginEmptyState(doc) {
		return SubtitleParsedPost{}, &fetch.Error{Kind: fetch.Unauthorized, Message: "login required"}
	}
	parsed, err := parseSubtitleDetailDocument(doc, detailURL)
	if err != nil {
		return SubtitleParsedPost{}, err
	}
	return finalizeSubtitlePost(parsed), nil
}

func parseSubtitleDetailDocument(doc *goquery.Document, detailURL string) (SubtitleParsedPost, error) {
	first := doc.Find("article.post").First()
	if first.Length() == 0 {
		return SubtitleParsedPost{}, &fetch.Error{Kind: fetch.ParseError, Message: "subtitle post body not found"}
	}
	canonicalURL, resourceID, err := canonicalDetailURL(detailURL)
	if err != nil {
		return SubtitleParsedPost{}, &fetch.Error{Kind: fetch.ParseError, Message: err.Error()}
	}
	post := domain.ContentPost{
		SourceID: SourceID, ExternalID: resourceID, URL: canonicalURL,
	}
	title := doc.Find("h1").First().Clone()
	title.Find(".topic-tags").Remove()
	post.Title = cleanText(title.Text())
	if post.Title == "" {
		post.ParseWarnings = append(post.ParseWarnings, "missing_title")
	}
	post.Author = cleanText(first.Find(".author-name a").First().Text())
	if post.Author == "" {
		post.ParseWarnings = append(post.ParseWarnings, "missing_author")
	}
	post.PublishedAt = detailPublishedAt(first)
	if post.PublishedAt == "" {
		post.ParseWarnings = append(post.ParseWarnings, "missing_published_at")
	}
	body := first.Find(".post-content .post-text .protected-text.discuz-body").First()
	post.BodyText = redactResourceLinks(cleanText(body.Text()))
	if post.BodyText == "" {
		post.ParseWarnings = append(post.ParseWarnings, "missing_body")
	}

	var parsed SubtitleParsedPost
	parsed.Post = post
	attachments := parseSubtitleAttachments(doc)
	for _, attachment := range attachments {
		parsed.Attachments = append(parsed.Attachments, attachment)
		if attachment.Name == "" {
			parsed.Post.ParseWarnings = append(parsed.Post.ParseWarnings, "unparsable_attachment")
			continue
		}
		if !supportedSubtitleFile(attachment.Name) {
			parsed.Post.ParseWarnings = append(parsed.Post.ParseWarnings, "unsupported_attachment")
			continue
		}
		if attachment.SizeBytes == 0 {
			parsed.Post.ParseWarnings = append(parsed.Post.ParseWarnings, attachmentSizeMissingWarning)
		}
		if attachment.RequiresLogin {
			parsed.Post.ParseWarnings = append(parsed.Post.ParseWarnings, attachmentRequiresLogin)
		}
		parsed.Resources = append(parsed.Resources, domain.Resource{
			SourceID: SourceID, AssetType: subtitleAssetType,
			URI: canonicalURL,
			// The detail page plus attachment name identifies this subtitle
			// metadata without downloading the attachment. The download URL is
			// intentionally not persisted as the resource URI.
			URIHash:     domain.HashName(canonicalURL + "\x00" + attachment.Name),
			Name:        post.Title,
			SizeBytes:   attachment.SizeBytes,
			PublishedAt: post.PublishedAt,
			Attachment:  attachment.Name,
			BodyText:    post.BodyText,
		})
	}
	parsed.ParseWarnings = parsed.Post.ParseWarnings
	return parsed, nil
}

func finalizeSubtitlePost(parsed SubtitleParsedPost) SubtitleParsedPost {
	parsed.Resources = dedupeResources(parsed.Resources)
	code, ambiguous, warnings := codesFor(&parsed.Post, parsed.Resources)
	parsed.Code = code
	parsed.AmbiguousCodes = ambiguous
	parsed.ParseWarnings = mergeWarnings(parsed.ParseWarnings, warnings...)
	if len(parsed.Resources) == 0 {
		parsed.ParseWarnings = mergeWarnings(parsed.ParseWarnings, "missing_resource")
	}
	parsed.ParseWarnings = uniqueWarnings(parsed.ParseWarnings)
	parsed.Post.ParseWarnings = parsed.ParseWarnings
	parsed.Post.ContentHash = contentHashFor(parsed.Post, parsed.Resources)
	return parsed
}

func parseSubtitleAttachments(doc *goquery.Document) []SubtitleAttachment {
	var attachments []SubtitleAttachment
	doc.Find("section.attachments-section article.attachment").Each(func(_ int, item *goquery.Selection) {
		name := cleanText(item.Find(".file-name").First().Text())
		if name == "" {
			name = strings.TrimSpace(item.Find(".file-name").First().AttrOr("title", ""))
		}
		meta := cleanText(item.Find(".file-meta").Text())
		attachment := SubtitleAttachment{
			Name:          name,
			RequiresLogin: strings.Contains(meta, "需登入") || strings.Contains(meta, "需要登入"),
		}
		attachment.SizeBytes = parseSubtitleSize(item.Find(".file-meta span"))
		attachment.URL = subtitleAttachmentDownloadLink(item)
		attachments = append(attachments, attachment)
	})
	return attachments
}

func subtitleAttachmentDownloadLink(item *goquery.Selection) string {
	var link string
	item.Find(".file-get a[href]").EachWithBreak(func(_ int, anchor *goquery.Selection) bool {
		candidate := strings.TrimSpace(anchor.AttrOr("href", ""))
		if candidate == "" || candidate == "#" || isAuthRoute(candidate) {
			return true
		}
		link = candidate
		return false
	})
	return link
}

func isAuthRoute(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return true
	}
	path := strings.ToLower(strings.TrimRight(parsed.Path, "/"))
	switch path {
	case "login", "register", "/login", "/register":
		return true
	default:
		return strings.HasSuffix(path, "/login") || strings.HasSuffix(path, "/register")
	}
}

func parseSubtitleSize(spans *goquery.Selection) int64 {
	var size int64
	spans.EachWithBreak(func(_ int, span *goquery.Selection) bool {
		parsed, ok := parseDisplayedSize(cleanText(span.Text()))
		if ok {
			size = parsed
			return false
		}
		return true
	})
	return size
}

var displayedSizePattern = regexp.MustCompile(`(?i)^([0-9]+(?:\.[0-9]+)?)\s*(B|KB|MB|GB)$`)

// parseDisplayedSize treats the site's KB/MB/GB labels as decimal display
// units, matching their ordinary meaning: 38.7 KB is 38,700 bytes.
func parseDisplayedSize(raw string) (int64, bool) {
	matches := displayedSizePattern.FindStringSubmatch(strings.TrimSpace(raw))
	if len(matches) != 3 {
		return 0, false
	}
	value, err := strconv.ParseFloat(matches[1], 64)
	if err != nil || value < 0 {
		return 0, false
	}
	multiplier := float64(1)
	switch strings.ToUpper(matches[2]) {
	case "KB":
		multiplier = 1_000
	case "MB":
		multiplier = 1_000_000
	case "GB":
		multiplier = 1_000_000_000
	}
	return int64(math.Round(value * multiplier)), true
}

func supportedSubtitleFile(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, suffix := range []string{".zip", ".rar", ".7z", ".srt", ".ass", ".ssa", ".vtt", ".sub", ".idx"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}
