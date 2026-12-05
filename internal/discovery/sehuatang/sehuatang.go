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
	ID                  string       `json:"id"`
	Name                string       `json:"name"`
	Group               string       `json:"group,omitempty"`
	Kind                string       `json:"kind,omitempty"`
	Note                string       `json:"note,omitempty"`
	ThreadTypes         []ThreadType `json:"thread_types,omitempty"`
	DefaultThreadTypeID string       `json:"default_thread_type_id,omitempty"`
}

type ThreadType struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Recommended bool   `json:"recommended,omitempty"`
}

const (
	ForumKindMedia      = "media"
	ForumKindVideo      = "video"
	ForumKindSubtitle   = "subtitle"
	ForumKindImage      = "image"
	ForumKindLiterature = "literature"
	ForumKindDiscussion = "discussion"
	ForumKindAI         = "ai"
)

var comprehensiveThreadTypes = []ThreadType{
	{ID: "716", Name: "情色分享", Recommended: true},
	{ID: "713", Name: "图文故事", Recommended: true},
	{ID: "714", Name: "盘点推荐", Recommended: true},
	{ID: "715", Name: "今日话题"},
	{ID: "711", Name: "心情感悟"},
	{ID: "709", Name: "困惑求助"},
	{ID: "710", Name: "技术交流"},
	{ID: "712", Name: "AV新闻"},
	{ID: "843", Name: "投稿"},
	{ID: "662", Name: "版务"},
}

var collectionExcludedGroups = map[string]struct{}{
	"在线视频区": {},
	"色花文学":  {},
	"色花图片":  {},
	"原档收藏":  {},
}

var forums = []Forum{
	{ID: "2", Name: "国产原创", Group: "原创BT电影", Kind: ForumKindMedia},
	{ID: "36", Name: "亚洲无码", Group: "原创BT电影", Kind: ForumKindMedia},
	{ID: "37", Name: "亚洲有码", Group: "原创BT电影", Kind: ForumKindMedia},
	{ID: "103", Name: "高清中文字幕", Group: "原创BT电影", Kind: ForumKindMedia},
	{ID: "107", Name: "三级写真", Group: "原创BT电影", Kind: ForumKindMedia},
	{ID: "160", Name: "VR视频", Group: "原创BT电影", Kind: ForumKindMedia},
	{ID: "104", Name: "素人有码", Group: "原创BT电影", Kind: ForumKindMedia},
	{ID: "38", Name: "欧美无码", Group: "原创BT电影", Kind: ForumKindMedia},
	{ID: "151", Name: "4K原版", Group: "原创BT电影", Kind: ForumKindMedia},
	{ID: "152", Name: "韩国主播", Group: "原创BT电影", Kind: ForumKindMedia},
	{ID: "39", Name: "动漫原创", Group: "原创BT电影", Kind: ForumKindMedia},
	{ID: "106", Name: "每日合集", Group: "原创BT电影", Kind: ForumKindMedia},

	{ID: "41", Name: "国产自拍", Group: "在线视频区", Kind: ForumKindVideo},
	{ID: "109", Name: "中文字幕", Group: "在线视频区", Kind: ForumKindVideo},
	{ID: "42", Name: "日韩无码", Group: "在线视频区", Kind: ForumKindVideo},
	{ID: "43", Name: "日韩有码", Group: "在线视频区", Kind: ForumKindVideo},
	{ID: "44", Name: "欧美风情", Group: "在线视频区", Kind: ForumKindVideo},
	{ID: "45", Name: "卡通动漫", Group: "在线视频区", Kind: ForumKindVideo},
	{ID: "46", Name: "剧情三级", Group: "在线视频区", Kind: ForumKindVideo},

	{ID: "145", Name: "自提字幕区", Group: "原档收藏", Kind: ForumKindSubtitle},
	{ID: "146", Name: "自译字幕区", Group: "原档收藏", Kind: ForumKindSubtitle},
	{ID: "121", Name: "字幕分享区", Group: "原档收藏", Kind: ForumKindSubtitle},
	{ID: "159", Name: "新作区", Group: "原档收藏", Kind: ForumKindMedia},

	{ID: "155", Name: "原创自拍区", Group: "色花图片", Kind: ForumKindImage},
	{ID: "125", Name: "转贴自拍", Group: "色花图片", Kind: ForumKindImage},
	{ID: "50", Name: "华人街拍区", Group: "色花图片", Kind: ForumKindImage},
	{ID: "48", Name: "亚洲性爱", Group: "色花图片", Kind: ForumKindImage},
	{ID: "49", Name: "欧美性爱", Group: "色花图片", Kind: ForumKindImage},
	{ID: "117", Name: "卡通动漫", Group: "色花图片", Kind: ForumKindImage},
	{ID: "165", Name: "套图下载", Group: "色花图片", Kind: ForumKindImage},

	{ID: "154", Name: "原创小说", Group: "色花文学", Kind: ForumKindLiterature},
	{ID: "135", Name: "乱伦人妻", Group: "色花文学", Kind: ForumKindLiterature},
	{ID: "137", Name: "青春校园", Group: "色花文学", Kind: ForumKindLiterature},
	{ID: "138", Name: "武侠虚幻", Group: "色花文学", Kind: ForumKindLiterature},
	{ID: "136", Name: "激情都市", Group: "色花文学", Kind: ForumKindLiterature},
	{ID: "139", Name: "TXT小说下载", Group: "色花文学", Kind: ForumKindLiterature},

	{ID: "172", Name: "AI短剧", Group: "AI综合区", Kind: ForumKindAI},
	{ID: "166", Name: "AI专区", Group: "AI综合区", Kind: ForumKindAI},
	{ID: "174", Name: "AI交流", Group: "AI综合区", Kind: ForumKindDiscussion},

	{
		ID: "95", Name: "综合讨论区", Group: "综合讨论区", Kind: ForumKindDiscussion,
		Note:        "综合区主题很杂，默认只采集情色分享；图文故事、盘点推荐可按需切换，避免把版务和 AV 新闻当资源抓取。",
		ThreadTypes: comprehensiveThreadTypes, DefaultThreadTypeID: "716",
	},
	{ID: "141", Name: "网友原创区", Group: "综合讨论区", Kind: ForumKindDiscussion},
	{ID: "142", Name: "转帖交流区", Group: "综合讨论区", Kind: ForumKindDiscussion},
	{ID: "143", Name: "求片问答悬赏区", Group: "综合讨论区", Kind: ForumKindDiscussion},
	{ID: "96", Name: "投诉建议区", Group: "综合讨论区", Kind: ForumKindDiscussion},
	{ID: "150", Name: "禁言申诉区", Group: "综合讨论区", Kind: ForumKindDiscussion},
	{ID: "97", Name: "资源出售区", Group: "综合讨论区", Kind: ForumKindDiscussion},
	{ID: "157", Name: "投稿送邀请码", Group: "综合讨论区", Kind: ForumKindDiscussion},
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
	typeID   string
	maxPages int
	progress func(SyncProgress)
}

type ThreadSummary struct {
	ExternalID     string   `json:"external_id"`
	ForumID        string   `json:"forum_id,omitempty"`
	URL            string   `json:"url,omitempty"`
	Title          string   `json:"title,omitempty"`
	Author         string   `json:"author,omitempty"`
	PublishedAt    string   `json:"published_at,omitempty"`
	ThreadTypeID   string   `json:"thread_type_id,omitempty"`
	ThreadTypeName string   `json:"thread_type_name,omitempty"`
	Warnings       []string `json:"parse_warnings,omitempty"`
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

// SyncPages fetches a page range beginning at startPage. For a forum without
// thread-type filtering the source uses /forum-<fid>-<page>.html; other list
// URLs get their page query replaced. Both forms stay same-host.
func (c *Client) SyncPages(ctx context.Context, startPage, endPage int) (*SyncResult, error) {
	return c.SyncPagesStream(ctx, startPage, endPage, nil)
}

// SyncPagesStream behaves like SyncPages but calls emit after each thread has
// been parsed. Callers use it to persist one post per transaction so a later
// list or thread failure cannot discard work that already succeeded.
func (c *Client) SyncPagesStream(ctx context.Context, startPage, endPage int, emit func(ParsedPost) error) (*SyncResult, error) {
	if startPage <= 0 {
		startPage = 1
	}
	if endPage < startPage {
		endPage = startPage
	}
	listURL, err := c.resolveURL(c.listURL)
	if err != nil {
		return nil, errors.New("invalid SeHuaTang list URL")
	}
	parsed, err := url.Parse(listURL)
	if err != nil {
		return nil, errors.New("invalid SeHuaTang list URL")
	}
	forumID := forumIDFromListURL(listURL)
	if forumID == "" {
		return nil, errors.New("SeHuaTang list URL has no forum id")
	}
	firstURL := pageListURL(parsed, forumID, startPage)
	clone := *c
	clone.maxPages = endPage - startPage + 1
	if clone.maxPages > maxListPages {
		clone.maxPages = maxListPages
	}
	return clone.syncPageRange(ctx, firstURL, startPage, clone.maxPages, emit)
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
	if listURL, err := ForumListURLForType(forumID, clone.typeID); err == nil {
		clone.listURL = listURL
	}
	return &clone
}

func (c *Client) WithThreadType(typeID string) *Client {
	if c == nil {
		return nil
	}
	clone := *c
	typeID = strings.TrimSpace(typeID)
	forumID := forumIDFromListURL(clone.listURL)
	if listURL, err := ForumListURLForType(forumID, typeID); err == nil {
		clone.listURL = listURL
		clone.typeID = typeID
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
	return c.syncPageRange(ctx, listURL, 1, c.maxPages, nil)
}

// syncPageRange walks list pages and, for each new thread on a page, fetches
// and emits the parsed post immediately. Threads are therefore committed page
// by page instead of being buffered until every page and every thread finished.
func (c *Client) syncPageRange(ctx context.Context, listURL string, startPage, maxPages int, emit func(ParsedPost) error) (*SyncResult, error) {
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
	remaining := maxPages
	if remaining <= 0 || remaining > maxListPages {
		remaining = maxListPages
	}
	for pageIndex := startPage; currentURL != ""; pageIndex++ {
		if remaining <= 0 {
			result.Page.NextURL = ""
			break
		}
		remaining--
		if seenPages[currentURL] {
			break
		}
		seenPages[currentURL] = true
		c.report(SyncProgress{Stage: "list", Page: pageIndex})

		response, err := c.fetcher.Get(ctx, fetch.Request{
			SourceID: SourceID, URL: currentURL, Headers: c.headers(), Purpose: "sehuatang_list",
		})
		doc, err := validateHTMLResponse(response, err)
		if err != nil {
			return result, err
		}
		page, err := parseListDocument(doc, c.baseURL)
		if err != nil {
			return result, err
		}
		forumID := forumIDFromListURL(currentURL)
		pending := make([]pendingThread, 0, len(page.Threads))
		for _, thread := range page.Threads {
			if skipThreadSummary(thread) {
				continue
			}
			if seenThreads[thread.ExternalID] {
				continue
			}
			seenThreads[thread.ExternalID] = true
			thread.ForumID = forumID
			result.Page.Threads = append(result.Page.Threads, thread)
			pending = append(pending, pendingThread{summary: thread, forumID: forumID})
		}
		for index, thread := range pending {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			c.report(SyncProgress{
				Stage: "thread", ThreadsDone: index, ThreadsTotal: len(pending),
			})
			parsed, err := c.fetchThread(ctx, thread.summary)
			if err != nil {
				if !isRecoverableThreadError(err) {
					// Login loss, rate limiting, a network failure, a site-wide
					// challenge or cancellation must stop the run; the caller
					// still observes the posts committed so far.
					return result, err
				}
				parsed = placeholderParsedPost(thread.summary, thread.forumID, err)
			}
			if parsed.Post.ForumID == "" {
				parsed.Post.ForumID = thread.forumID
			}
			if emit == nil {
				// Preserve the historical slice contract for non-streaming
				// callers. Streaming callers persist each post immediately and
				// must not keep the whole run's full text resident here.
				result.Posts = append(result.Posts, parsed)
			}
			if emit != nil {
				if err := emit(parsed); err != nil {
					return result, err
				}
			}
			if index+1 == len(pending) {
				c.report(SyncProgress{
					Stage: "thread", ThreadsDone: index + 1, ThreadsTotal: len(pending),
				})
			}
		}
		result.Page.NextURL = page.NextURL
		if page.NextURL == "" {
			break
		}
		nextURL, err := c.resolveURL(page.NextURL)
		if err != nil {
			return result, errors.New("invalid SeHuaTang pagination URL")
		}
		if seenPages[nextURL] {
			result.Page.NextURL = ""
			break
		}
		currentURL = nextURL
	}
	result.Page.NextURL = ""
	return result, nil
}

func pageListURL(base *url.URL, forumID string, page int) string {
	if page <= 1 {
		return base.String()
	}
	clone := *base
	if clone.Query().Get("mod") == "forumdisplay" && clone.Query().Get("filter") == "" {
		clone.Path = "/forum-" + forumID + "-" + strconv.Itoa(page) + ".html"
		clone.RawQuery = ""
		return clone.String()
	}
	query := clone.Query()
	query.Set("page", strconv.Itoa(page))
	clone.RawQuery = query.Encode()
	return clone.String()
}

func skipThreadSummary(thread ThreadSummary) bool {
	switch strings.TrimSpace(thread.ThreadTypeName) {
	case "版务", "公告", "站务":
		return true
	default:
		return false
	}
}

func isRecoverableThreadError(err error) bool {
	var fetchErr *fetch.Error
	if !errors.As(err, &fetchErr) {
		return false
	}
	switch fetchErr.Kind {
	// A missing or forbidden thread is a per-thread condition that can be
	// recorded as a degraded post. Rate limiting and network failures are
	// run-level conditions: they must surface instead of turning into dozens
	// of placeholder posts.
	case fetch.NotFound, fetch.Forbidden, fetch.ParseError:
		return true
	default:
		return false
	}
}

func placeholderParsedPost(summary ThreadSummary, forumID string, err error) ParsedPost {
	warning := "thread_unavailable"
	var fetchErr *fetch.Error
	if errors.As(err, &fetchErr) && fetchErr.Kind == fetch.Forbidden {
		warning = "thread_permission_denied"
	}
	post := domain.ContentPost{
		SourceID: SourceID, ExternalID: summary.ExternalID, ForumID: forumID,
		Title: summary.Title, URL: summary.URL, Author: summary.Author,
		PublishedAt: summary.PublishedAt, Metadata: map[string]any{},
	}
	if forum, ok := ForumByID(forumID); ok {
		post.Metadata["forum_group"] = forum.Group
		post.Metadata["forum_kind"] = forum.Kind
	}
	if summary.ThreadTypeID != "" {
		post.Metadata["thread_type_id"] = summary.ThreadTypeID
	}
	if summary.ThreadTypeName != "" {
		post.Metadata["thread_type"] = summary.ThreadTypeName
	}
	post.ParseWarnings = append(post.ParseWarnings, summary.Warnings...)
	post.ParseWarnings = append(post.ParseWarnings, warning)
	post.ParseWarnings = uniqueWarnings(post.ParseWarnings)
	post.ContentHash = contentHash(post, nil)
	return ParsedPost{
		Post: post, Resources: []domain.Resource{},
		ParseWarnings: append([]string(nil), post.ParseWarnings...),
	}
}

func (c *Client) report(progress SyncProgress) {
	if c != nil && c.progress != nil {
		c.progress(progress)
	}
}

func Forums() []Forum {
	out := make([]Forum, len(forums))
	for index, forum := range forums {
		out[index] = cloneForum(forum)
	}
	return out
}

func CollectionForums() []Forum {
	out := make([]Forum, 0, len(forums))
	for _, forum := range forums {
		if _, excluded := collectionExcludedGroups[forum.Group]; excluded {
			continue
		}
		out = append(out, cloneForum(forum))
	}
	return out
}

func IsCollectionForum(forumID string) bool {
	forum, ok := ForumByID(forumID)
	if !ok {
		return false
	}
	_, excluded := collectionExcludedGroups[forum.Group]
	return !excluded
}

func cloneForum(forum Forum) Forum {
	forum.ThreadTypes = append([]ThreadType(nil), forum.ThreadTypes...)
	return forum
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

func ForumListURLForType(forumID, typeID string) (string, error) {
	base, err := ForumListURL(forumID)
	if err != nil {
		return "", err
	}
	typeID = strings.TrimSpace(typeID)
	if typeID == "" {
		return base, nil
	}
	forum, ok := ForumByID(forumID)
	if !ok {
		return "", errors.New("unknown sehuatang forum")
	}
	for _, threadType := range forum.ThreadTypes {
		if threadType.ID != typeID {
			continue
		}
		return "/forum.php?mod=forumdisplay&fid=" + strings.TrimSpace(forumID) +
			"&filter=typeid&typeid=" + typeID + "&page=1", nil
	}
	return "", errors.New("sehuatang thread type is not available for this forum")
}

func ForumThreadType(forumID, typeID string) (ThreadType, bool) {
	forum, ok := ForumByID(forumID)
	if !ok {
		return ThreadType{}, false
	}
	typeID = strings.TrimSpace(typeID)
	for _, threadType := range forum.ThreadTypes {
		if threadType.ID == typeID {
			return threadType, true
		}
	}
	return ThreadType{}, false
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
	if parsed.Post.ForumID == "" {
		parsed.Post.ForumID = summary.ForumID
	}
	if parsed.Post.Metadata == nil {
		parsed.Post.Metadata = make(map[string]any)
	}
	if forum, ok := ForumByID(parsed.Post.ForumID); ok {
		parsed.Post.Metadata["forum_group"] = forum.Group
		parsed.Post.Metadata["forum_kind"] = forum.Kind
	}
	if summary.ThreadTypeID != "" {
		parsed.Post.Metadata["thread_type_id"] = summary.ThreadTypeID
	}
	if summary.ThreadTypeName != "" {
		parsed.Post.Metadata["thread_type"] = summary.ThreadTypeName
	}
	for _, attachment := range attachments {
		if attachment.Kind == "torrent_file" {
			resource, warnings, err := c.fetchTorrentAttachment(ctx, attachment, parsed.Post)
			if err != nil {
				return ParsedPost{}, err
			}
			parsed.ParseWarnings = append(parsed.ParseWarnings, warnings...)
			if resource != nil {
				parsed.Resources = append(parsed.Resources, *resource)
			}
			continue
		}
		parsed.Resources = append(parsed.Resources, attachmentResource(attachment, parsed.Post))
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
	parsed.Post.Metadata["image_count"] = len(parsed.Post.Images)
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
		typeAnchor := row.Find("th em a[href*='typeid=']").First()
		thread.ThreadTypeName = cleanText(typeAnchor.Text())
		thread.ThreadTypeID = queryValueFromHref(typeAnchor.AttrOr("href", ""), "typeid")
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
	if destination.ForumID == "" {
		destination.ForumID = source.ForumID
	}
	if destination.ThreadTypeID == "" {
		destination.ThreadTypeID = source.ThreadTypeID
	}
	if destination.ThreadTypeName == "" {
		destination.ThreadTypeName = source.ThreadTypeName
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
	Name      string
	URL       string
	SizeBytes int64
	Kind      string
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
		resource, warning := resourceFromLink(raw, post)
		if warning != "" {
			post.ParseWarnings = append(post.ParseWarnings, warning)
			return
		}
		if resource != nil {
			resources = append(resources, *resource)
		}
	})
	bodySelection.Find("a[href]").Each(func(_ int, anchor *goquery.Selection) {
		raw := strings.TrimSpace(anchor.AttrOr("href", ""))
		resource, warning := resourceFromLink(raw, post)
		if warning != "" {
			post.ParseWarnings = append(post.ParseWarnings, warning)
			return
		}
		if resource != nil {
			resources = append(resources, *resource)
		}
	})
	for _, match := range resourceLinkPattern.FindAllString(bodySelection.Text(), -1) {
		resource, warning := resourceFromLink(match, post)
		if warning != "" {
			post.ParseWarnings = append(post.ParseWarnings, warning)
			continue
		}
		if resource != nil {
			resources = append(resources, *resource)
		}
	}
	for _, raw := range externalLinkPattern.FindAllString(bodySelection.Text(), -1) {
		raw = strings.TrimRight(strings.TrimSpace(raw), ".,;，。；）)")
		provider, ok := externalLinkProvider(raw)
		if !ok {
			continue
		}
		resources = append(resources, domain.Resource{
			SourceID: SourceID, AssetType: "external_link", URI: raw,
			URIHash: domain.HashName(raw), Name: provider + " 链接",
			PublishedAt: post.PublishedAt, BodyText: post.BodyText,
			Metadata: map[string]any{"provider": provider},
		})
	}

	var attachments []attachmentRef
	first.Find("dl.tattl > dd").Each(func(_ int, item *goquery.Selection) {
		anchor := item.Find("p.attnm > a[id^=aid]").First()
		if anchor.Length() == 0 {
			anchor = item.Find("a[id^=aid]").First()
		}
		if anchor.Length() == 0 {
			return
		}
		name := cleanText(anchor.Text())
		href := strings.TrimSpace(anchor.AttrOr("href", ""))
		attachmentURL := resolveURLValue(baseURL, href)
		if name == "" || attachmentURL == "" {
			post.ParseWarnings = append(post.ParseWarnings, "unparsable_attachment")
			return
		}
		attachments = append(attachments, attachmentRef{
			Name: name, URL: attachmentURL,
			SizeBytes: parseAttachmentSize(item.Text()),
			Kind:      attachmentAssetType(name),
		})
	})
	post.BodyText = redactResourceLinks(post.BodyText)
	for index := range resources {
		resources[index].BodyText = post.BodyText
	}
	return ParsedPost{Post: post, Resources: resources, ParseWarnings: post.ParseWarnings}, attachments, nil
}

func resourceFromLink(raw string, post domain.ContentPost) (*domain.Resource, string) {
	raw = strings.TrimSpace(raw)
	lower := strings.ToLower(raw)
	switch {
	case strings.HasPrefix(lower, "magnet:"):
		infohash, err := parseMagnetInfohash(raw)
		if err != nil {
			return nil, "unparsable_magnet"
		}
		return &domain.Resource{
			SourceID: SourceID, AssetType: "magnet", URI: raw,
			URIHash: domain.HashName(raw), Infohash: infohash,
			Name: post.Title, PublishedAt: post.PublishedAt, BodyText: post.BodyText,
		}, ""
	case strings.HasPrefix(lower, "ed2k://"):
		name, size, hash, err := parseED2K(raw)
		if err != nil {
			return nil, "unparsable_ed2k"
		}
		return &domain.Resource{
			SourceID: SourceID, AssetType: "ed2k", URI: raw,
			URIHash: domain.HashName(raw), ED2KHash: hash, Name: name,
			SizeBytes: size, PublishedAt: post.PublishedAt, BodyText: post.BodyText,
		}, ""
	case strings.Contains(lower, "magnet:") || strings.Contains(lower, "ed2k://"):
		return nil, "unparsable_resource_link"
	default:
		return nil, ""
	}
}

func attachmentAssetType(name string) string {
	extension := ""
	if index := strings.LastIndex(name, "."); index >= 0 {
		extension = strings.ToLower(strings.TrimSpace(name[index:]))
	}
	switch extension {
	case ".torrent":
		return "torrent_file"
	case ".ass", ".srt", ".ssa", ".sup", ".vtt", ".sub", ".idx":
		return "subtitle_file"
	case ".zip", ".rar", ".7z", ".tar", ".gz":
		return "archive_file"
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp":
		return "image_file"
	default:
		return "attachment_file"
	}
}

func attachmentResource(ref attachmentRef, post domain.ContentPost) domain.Resource {
	return domain.Resource{
		SourceID: SourceID, AssetType: ref.Kind, URI: ref.URL,
		URIHash: domain.HashName(ref.URL), Name: ref.Name,
		SizeBytes: ref.SizeBytes, PublishedAt: post.PublishedAt,
		Attachment: ref.Name, BodyText: post.BodyText,
	}
}

var (
	attachmentSizePattern = regexp.MustCompile(`(?i)([0-9]+(?:\.[0-9]+)?)\s*(TB|GB|MB|KB|B)`)
	externalLinkPattern   = regexp.MustCompile(`(?i)https?://[^\s<>"']+`)
)

func parseAttachmentSize(value string) int64 {
	captures := attachmentSizePattern.FindStringSubmatch(strings.TrimSpace(value))
	if len(captures) != 3 {
		return 0
	}
	amount, err := strconv.ParseFloat(captures[1], 64)
	if err != nil || amount <= 0 {
		return 0
	}
	multipliers := map[string]float64{
		"B": 1, "KB": 1 << 10, "MB": 1 << 20, "GB": 1 << 30, "TB": 1 << 40,
	}
	multiplier := multipliers[strings.ToUpper(captures[2])]
	if multiplier == 0 {
		return 0
	}
	return int64(amount * multiplier)
}

func externalLinkProvider(raw string) (string, bool) {
	parsed, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), ".,;，。；）)"))
	if err != nil || parsed.Host == "" {
		return "", false
	}
	host := strings.ToLower(parsed.Hostname())
	providers := []struct {
		host string
		name string
	}{
		{"115.com", "115"}, {"115cdn.com", "115"}, {"anxia.com", "115"},
		{"quark.cn", "夸克"}, {"pan.quark.cn", "夸克"},
		{"alipan.com", "阿里云盘"}, {"aliyundrive.com", "阿里云盘"},
		{"pan.baidu.com", "百度网盘"}, {"yun.baidu.com", "百度网盘"},
		{"mega.nz", "MEGA"}, {"drive.google.com", "Google Drive"},
		{"pixeldrain.com", "Pixeldrain"}, {"gofile.io", "GoFile"},
		{"1fichier.com", "1Fichier"}, {"mediafire.com", "MediaFire"},
		{"terabox.com", "Terabox"}, {"123pan.com", "123 云盘"},
		{"lanzou.com", "蓝奏云"}, {"lanzoui.com", "蓝奏云"},
		{"cloud.189.cn", "天翼云盘"}, {"caiyun.139.com", "移动云盘"},
	}
	for _, provider := range providers {
		if host == provider.host || strings.HasSuffix(host, "."+provider.host) {
			return provider.name, true
		}
	}
	return "", false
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
			strings.Contains(lower, "/static/image/") ||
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

	forumPrettyPathPattern = regexp.MustCompile(`(?i)^/forum-(\d+)(?:-\d+)?\.html$`)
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
	if fid := strings.TrimSpace(parsed.Query().Get("fid")); fid != "" {
		return fid
	}
	// Discuz renders later pages of an unfiltered forum as
	// /forum-<fid>-<page>.html, which carries the board id in the path only.
	if captures := forumPrettyPathPattern.FindStringSubmatch(parsed.Path); len(captures) == 2 {
		return captures[1]
	}
	return ""
}

func queryValueFromHref(raw, key string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(parsed.Query().Get(key))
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
