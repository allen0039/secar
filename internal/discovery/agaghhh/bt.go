package agaghhh

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
	"mgb-light/internal/torrentmeta"
)

const (
	maxTorrentBytes     = 5 << 20
	maxBTListPages      = 20
	btListRequestKind   = "agaghhh_bt_list"
	btDetailRequestKind = "agaghhh_bt_detail"
	btAttachRequestKind = "agaghhh_bt_attachment"
)

// BTClient is intentionally separate from the subtitle and 4K adapters. It
// only understands the two DOM shapes proven by the BT list/detail fixtures.
type BTClient struct {
	fetcher  Fetcher
	baseURL  string
	cookie   string
	listURL  string
	maxPages int
}

type BTThreadSummary struct {
	ExternalID  string   `json:"external_id"`
	URL         string   `json:"url,omitempty"`
	Title       string   `json:"title,omitempty"`
	Author      string   `json:"author,omitempty"`
	PublishedAt string   `json:"published_at,omitempty"`
	Warnings    []string `json:"parse_warnings,omitempty"`
}

type BTListPage struct {
	Threads []BTThreadSummary `json:"threads"`
	NextURL string            `json:"-"`
}

type BTTorrentAttachment struct {
	Name          string `json:"name,omitempty"`
	URL           string `json:"-"`
	RequiresLogin bool   `json:"-"`
}

type BTParsedPost struct {
	Post           domain.ContentPost    `json:"post"`
	Code           string                `json:"code,omitempty"`
	AmbiguousCodes []string              `json:"ambiguous_codes,omitempty"`
	Resources      []domain.Resource     `json:"resources"`
	Attachments    []BTTorrentAttachment `json:"-"`
	ParseWarnings  []string              `json:"parse_warnings,omitempty"`
}

type BTSyncResult struct {
	ListURL string         `json:"list_url"`
	Page    BTListPage     `json:"page"`
	Posts   []BTParsedPost `json:"posts"`
}

func NewBTClient(fetcher Fetcher, baseURL, cookie string) *BTClient {
	return &BTClient{
		fetcher: fetcher, baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/",
		cookie: cookie, listURL: "/",
		maxPages: maxBTListPages,
	}
}

func NewBTFromFixture(fixture *Fixture) *BTClient {
	if fixture == nil {
		return NewBTClient(nil, "", "")
	}
	client := NewBTClient(fixture.Fetcher(), fixture.BaseURL(), "")
	if listURL, err := fixture.RoleURL("bt-list"); err == nil {
		client.listURL = listURL
	}
	return client
}

func NewBTClientFromFixture(fixture *Fixture) *BTClient {
	return NewBTFromFixture(fixture)
}

func (c *BTClient) WithListURL(raw string) *BTClient {
	if c == nil {
		return nil
	}
	clone := *c
	clone.listURL = strings.TrimSpace(raw)
	return &clone
}

func (c *BTClient) WithMaxPages(limit int) *BTClient {
	if c == nil {
		return nil
	}
	clone := *c
	if limit <= 0 || limit > maxBTListPages {
		limit = maxBTListPages
	}
	clone.maxPages = limit
	return &clone
}

func (c *BTClient) SyncOnce(ctx context.Context) (*BTSyncResult, error) {
	if c == nil || c.fetcher == nil {
		return nil, errors.New("bt fetcher is unavailable")
	}
	listURL, err := resolveSameHostURL(c.baseURL, c.listURL)
	if err != nil {
		return nil, errors.New("invalid BT list URL")
	}
	return c.SyncOnceURL(ctx, listURL)
}

func (c *BTClient) SyncOnceURL(ctx context.Context, listURL string) (*BTSyncResult, error) {
	if c == nil || c.fetcher == nil {
		return nil, errors.New("bt fetcher is unavailable")
	}
	currentURL, err := resolveSameHostURL(c.baseURL, listURL)
	if err != nil {
		return nil, errors.New("invalid BT list URL")
	}
	result := &BTSyncResult{ListURL: currentURL, Page: BTListPage{Threads: []BTThreadSummary{}}, Posts: []BTParsedPost{}}
	seenPages := make(map[string]bool)
	seenPosts := make(map[string]bool)
	for pageIndex := 0; currentURL != ""; pageIndex++ {
		limit := c.maxPages
		if limit <= 0 {
			limit = maxBTListPages
		}
		if pageIndex >= limit {
			return nil, &fetch.Error{Kind: fetch.ParseError, Message: "BT pagination limit exceeded"}
		}
		if seenPages[currentURL] {
			break
		}
		seenPages[currentURL] = true

		response, err := c.fetcher.Get(ctx, fetch.Request{
			SourceID: SourceID, URL: currentURL, Headers: requestHeaders(c.cookie),
			Purpose: btListRequestKind,
		})
		doc, err := validateHTMLResponse(response, err)
		if err != nil {
			return nil, err
		}
		page, err := parseBTListDocument(doc, c.baseURL, currentURL)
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
			return nil, errors.New("invalid BT pagination URL")
		}
		if seenPages[nextURL] {
			result.Page.NextURL = ""
			break
		}
		currentURL = nextURL
	}
	return result, nil
}

func (c *BTClient) FetchPost(ctx context.Context, summary BTThreadSummary) (BTParsedPost, error) {
	if c == nil || c.fetcher == nil {
		return BTParsedPost{}, errors.New("bt fetcher is unavailable")
	}
	if strings.TrimSpace(summary.URL) == "" {
		return BTParsedPost{}, &fetch.Error{Kind: fetch.ParseError, Message: "BT post URL is unavailable"}
	}
	parsed, err := c.FetchPostURL(ctx, summary.URL)
	if err != nil {
		return BTParsedPost{}, err
	}
	parsed.Post.ExternalID = summary.ExternalID
	return parsed, nil
}

func (c *BTClient) FetchPostURL(ctx context.Context, detailURL string) (BTParsedPost, error) {
	if c == nil || c.fetcher == nil {
		return BTParsedPost{}, errors.New("bt fetcher is unavailable")
	}
	resolved, err := resolveSameHostURL(c.baseURL, detailURL)
	if err != nil {
		return BTParsedPost{}, errors.New("invalid BT detail URL")
	}
	response, err := c.fetcher.Get(ctx, fetch.Request{
		SourceID: SourceID, URL: resolved, Headers: requestHeaders(c.cookie),
		Purpose: btDetailRequestKind,
	})
	doc, err := validateHTMLResponse(response, err)
	if err != nil {
		return BTParsedPost{}, err
	}
	parsed, err := parseBTDetailDocument(doc, resolved, c.baseURL)
	if err != nil {
		return BTParsedPost{}, err
	}
	for _, attachment := range parsed.Attachments {
		resource, warnings, err := c.fetchTorrentAttachment(ctx, attachment, parsed.Post)
		if err != nil {
			return BTParsedPost{}, err
		}
		parsed.ParseWarnings = mergeWarnings(parsed.ParseWarnings, warnings...)
		if resource != nil {
			parsed.Resources = append(parsed.Resources, *resource)
		}
	}
	return finalizeBTParsedPost(parsed), nil
}

func finalizeBTParsedPost(parsed BTParsedPost) BTParsedPost {
	parsed.Resources = dedupeResources(parsed.Resources)
	code, ambiguous, codeWarnings := codesFor(&parsed.Post, parsed.Resources)
	parsed.Code = code
	parsed.AmbiguousCodes = ambiguous
	parsed.ParseWarnings = mergeWarnings(parsed.ParseWarnings, codeWarnings...)
	if len(parsed.Resources) == 0 {
		parsed.ParseWarnings = mergeWarnings(parsed.ParseWarnings, "missing_resource")
	}
	parsed.ParseWarnings = uniqueWarnings(parsed.ParseWarnings)
	parsed.Post.ParseWarnings = parsed.ParseWarnings
	parsed.Post.ContentHash = contentHashFor(parsed.Post, parsed.Resources)
	return parsed
}

func ParseBTList(body []byte, baseURL, listURL string) (BTListPage, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return BTListPage{}, &fetch.Error{Kind: fetch.ParseError, Message: "malformed BT list page"}
	}
	return parseBTListDocument(doc, baseURL, listURL)
}

func parseBTListDocument(doc *goquery.Document, baseURL, listURL string) (BTListPage, error) {
	var page BTListPage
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
		thread := BTThreadSummary{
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
			mergeBTThreadSummary(&page.Threads[index], thread)
			return
		}
		positions[resourceID] = len(page.Threads)
		page.Threads = append(page.Threads, thread)
	})
	if len(page.Threads) == 0 {
		return BTListPage{}, &fetch.Error{Kind: fetch.ParseError, Message: "no BT topic cards found"}
	}
	nextURL, err := nextListPageURL(listURL, doc)
	if err != nil {
		return BTListPage{}, &fetch.Error{Kind: fetch.ParseError, Message: err.Error()}
	}
	page.NextURL = nextURL
	return page, nil
}

func mergeBTThreadSummary(destination *BTThreadSummary, source BTThreadSummary) {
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

func ParseBTDetail(body []byte, detailURL, baseURL string) (BTParsedPost, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return BTParsedPost{}, &fetch.Error{Kind: fetch.ParseError, Message: "malformed BT detail page"}
	}
	var finalURL *url.URL
	if parsed, parseErr := url.Parse(detailURL); parseErr == nil {
		finalURL = parsed
	}
	if reason := fetch.DetectChallenge(finalURL, nil, body); reason != "" {
		return BTParsedPost{}, &fetch.Error{Kind: fetch.Challenge, Message: reason}
	}
	if isLoginEmptyState(doc) {
		return BTParsedPost{}, &fetch.Error{Kind: fetch.Unauthorized, Message: "login required"}
	}
	parsed, err := parseBTDetailDocument(doc, detailURL, baseURL)
	if err != nil {
		return BTParsedPost{}, err
	}
	return finalizeBTParsedPost(parsed), nil
}

func parseBTDetailDocument(doc *goquery.Document, detailURL, baseURL string) (BTParsedPost, error) {
	first := doc.Find("article.post").First()
	if first.Length() == 0 {
		return BTParsedPost{}, &fetch.Error{Kind: fetch.ParseError, Message: "BT post body not found"}
	}
	canonicalURL, resourceID, err := canonicalDetailURL(detailURL)
	if err != nil {
		return BTParsedPost{}, &fetch.Error{Kind: fetch.ParseError, Message: err.Error()}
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
	bodySelection := first.Find(".post-content .post-text .protected-text.discuz-body").First()
	rawBody := cleanText(bodySelection.Text())
	post.BodyText = redactResourceLinks(rawBody)
	if post.BodyText == "" {
		post.ParseWarnings = append(post.ParseWarnings, "missing_body")
	}

	var parsed BTParsedPost
	parsed.Post = post
	for _, raw := range magnetPattern.FindAllString(rawBody, -1) {
		infohash, err := parseMagnetInfohash(raw)
		if err != nil {
			parsed.Post.ParseWarnings = append(parsed.Post.ParseWarnings, "unparsable_magnet")
			continue
		}
		canonicalMagnet := "magnet:?xt=urn:btih:" + infohash
		parsed.Resources = append(parsed.Resources, domain.Resource{
			SourceID: SourceID, AssetType: "magnet", URI: canonicalMagnet,
			URIHash: domain.HashName(canonicalMagnet), Infohash: infohash,
			Name: parsed.Post.Title, PublishedAt: parsed.Post.PublishedAt,
			BodyText: parsed.Post.BodyText,
		})
	}
	attachments, attachmentWarnings := parseBTAttachments(doc, baseURL)
	parsed.Attachments = attachments
	parsed.Post.ParseWarnings = mergeWarnings(parsed.Post.ParseWarnings, attachmentWarnings...)
	parsed.Resources = dedupeResources(parsed.Resources)
	parsed.ParseWarnings = parsed.Post.ParseWarnings
	return parsed, nil
}

func detailPublishedAt(post *goquery.Selection) string {
	if value := cleanText(post.Find(".post-info time").First().Text()); value != "" {
		return value
	}
	if value := cleanText(post.Find("time[datetime]").First().Text()); value != "" {
		return value
	}
	info := cleanText(post.Find(".post-info").First().Text())
	info = strings.TrimSpace(strings.TrimPrefix(info, "發表於"))
	return cleanText(info)
}

var (
	magnetPattern  = regexp.MustCompile(`(?i)magnet:\?[^\s<>"']+`)
	hexInfoHash    = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)
	base32InfoHash = regexp.MustCompile(`^[A-Za-z2-7]{32}$`)
)

func parseMagnetInfohash(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(parsed.Scheme, "magnet") {
		return "", errors.New("invalid magnet")
	}
	query, err := url.ParseQuery(parsed.RawQuery)
	if err != nil {
		return "", errors.New("invalid magnet query")
	}
	values := query["xt"]
	if len(values) != 1 {
		return "", errors.New("magnet infohash is unavailable")
	}
	value := strings.TrimSpace(values[0])
	const prefix = "urn:btih:"
	if len(value) < len(prefix) || !strings.EqualFold(value[:len(prefix)], prefix) {
		return "", errors.New("magnet infohash is unavailable")
	}
	hash := strings.TrimSpace(value[len(prefix):])
	switch {
	case hexInfoHash.MatchString(hash):
		return strings.ToLower(hash), nil
	case base32InfoHash.MatchString(hash):
		decoded, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(hash))
		if err == nil && len(decoded) == 20 {
			return hex.EncodeToString(decoded), nil
		}
	}
	return "", errors.New("magnet infohash is unavailable")
}

func parseBTAttachments(doc *goquery.Document, baseURL string) ([]BTTorrentAttachment, []string) {
	var attachments []BTTorrentAttachment
	var warnings []string
	doc.Find("section.attachments-section article.attachment").Each(func(_ int, item *goquery.Selection) {
		name := cleanText(item.Find(".file-name").First().Text())
		if name == "" {
			name = strings.TrimSpace(item.Find(".file-name").First().AttrOr("title", ""))
		}
		if !strings.HasSuffix(strings.ToLower(name), ".torrent") {
			return
		}
		meta := cleanText(item.Find(".file-meta").Text())
		attachment := BTTorrentAttachment{
			Name: name, RequiresLogin: strings.Contains(meta, "需登入") || strings.Contains(meta, "需要登入"),
		}
		hint := item.Find(".file-get a[href]").First()
		href := strings.TrimSpace(hint.AttrOr("href", ""))
		if href == "" {
			item.Find("a[href]").EachWithBreak(func(_ int, anchor *goquery.Selection) bool {
				candidate := strings.TrimSpace(anchor.AttrOr("href", ""))
				if candidate == "" || candidate == "#" ||
					strings.Contains(candidate, "/login") || strings.Contains(candidate, "/register") {
					return true
				}
				href = candidate
				return false
			})
		}
		if href != "" {
			resolved, err := resolveSameHostURL(baseURL, href)
			if err == nil {
				attachment.URL = resolved
			}
		}
		if attachment.URL == "" && !attachment.RequiresLogin {
			warnings = append(warnings, "unparsable_attachment")
			return
		}
		attachments = append(attachments, attachment)
	})
	return attachments, uniqueWarnings(warnings)
}

func (c *BTClient) fetchTorrentAttachment(ctx context.Context, ref BTTorrentAttachment, post domain.ContentPost) (*domain.Resource, []string, error) {
	if ref.RequiresLogin {
		return nil, []string{"attachment_requires_login"}, nil
	}
	if ref.URL == "" {
		return nil, []string{"unparsable_attachment"}, nil
	}
	response, err := c.fetcher.Get(ctx, fetch.Request{
		SourceID: SourceID, URL: ref.URL, Headers: requestHeaders(c.cookie),
		Purpose: btAttachRequestKind,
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
			return nil, nil, &fetch.Error{
				Kind: response.Kind, Status: response.Status,
				Message: "attachment requires a valid source session",
			}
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
	payload := append([]byte(nil), response.Body...)
	mimeType := response.Header.Get("Content-Type")
	if mimeType == "" {
		mimeType = "application/x-bittorrent"
	}
	resource := &domain.Resource{
		SourceID: SourceID, AssetType: "torrent_file", URI: ref.URL,
		URIHash: domain.HashName(ref.URL), Infohash: infohash,
		TorrentSHA1: hex.EncodeToString(sum[:]), Name: ref.Name,
		SizeBytes: int64(len(payload)), PublishedAt: post.PublishedAt,
		Attachment: ref.Name, BodyText: post.BodyText,
		Payload: &domain.TorrentPayload{
			FileName: ref.Name, MIMEType: mimeType, Size: int64(len(payload)),
			SHA256: domain.HashName(string(payload)), Data: payload,
		},
	}
	return resource, nil, nil
}
