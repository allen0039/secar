package api

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"mgb-light/internal/delivery"
	"mgb-light/internal/discovery/agaghhh"
	"mgb-light/internal/discovery/sehuatang"
	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
	"mgb-light/internal/store"
)

type collectionItemView struct {
	Post       domain.ContentPost `json:"post"`
	SourceID   string             `json:"source_id,omitempty"`
	SourceName string             `json:"source_name,omitempty"`
	ForumName  string             `json:"forum_name,omitempty"`
	ForumGroup string             `json:"forum_group,omitempty"`
	ForumKind  string             `json:"forum_kind,omitempty"`
	ThreadType string             `json:"thread_type,omitempty"`
	Excerpt    string             `json:"excerpt,omitempty"`
	// Body is the complete stored post text. Only the authenticated detail
	// endpoint fills it; list responses keep the historical excerpt-only shape.
	Body          string         `json:"body_text,omitempty"`
	Movie         *domain.Movie  `json:"movie,omitempty"`
	MovieStatus   string         `json:"movie_status"`
	Resources     []resourceView `json:"resources"`
	ResourceTypes []string       `json:"resource_types"`
	ImageCount    int            `json:"image_count"`
	TotalSize     int64          `json:"total_size"`
	SizeHint      int64          `json:"size_hint,omitempty"`
	SizeComplete  bool           `json:"size_complete"`
	SearchText    string         `json:"search_text,omitempty"`
}

var collectionSources = []struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}{
	{ID: sehuatang.SourceID, Name: "色花堂"},
	{ID: agaghhh.SourceID, Name: "x1080"},
}

func (s *Server) collectionResults(w http.ResponseWriter, r *http.Request) {
	sourceIDs, sources := collectionSourceCatalog()
	values := r.URL.Query()
	page := 1
	pageSize := parseLimit(values.Get("page_size"), 24, 100)
	if strings.TrimSpace(values.Get("page")) == "" {
		pageSize = parseLimit(values.Get("limit"), 100, 500)
	} else {
		page = parseLimit(values.Get("page"), 1, 1_000_000)
	}
	// The console list only needs to know whether a next page exists. Other
	// callers keep the exact count and the historical total field.
	skipCount := values.Get("count") == "0"
	pageData, err := s.App.Store.CollectionPostsPage(r.Context(), store.CollectionPostQuery{
		SourceIDs:    sourceIDs,
		SourceID:     values.Get("source"),
		ForumID:      values.Get("forum"),
		Search:       values.Get("q"),
		ResourceType: values.Get("type"),
		Status:       values.Get("status"),
		Sort:         values.Get("sort"),
		Page:         page,
		PageSize:     pageSize,
		SkipCount:    skipCount,
		Lightweight:  skipCount,
	})
	if err != nil {
		s.internalError(w, err)
		return
	}
	// The historical list response exposed only the excerpt (ContentPost's
	// BodyText is not serialized); keep that shape for every caller. The
	// complete stored text is available from the authenticated detail endpoint.
	items, err := s.collectionItems(r, pageData.Posts, false)
	if err != nil {
		s.internalError(w, err)
		return
	}
	total := pageData.Total
	pages := 1
	if skipCount {
		pages = page
		if pageData.HasMore {
			pages = page + 1
		}
	} else if total > 0 {
		pages = (total + pageSize - 1) / pageSize
	}
	result := map[string]any{
		"source":    sehuatang.SourceID,
		"sources":   sources,
		"items":     items,
		"page":      page,
		"page_size": pageSize,
		"pages":     pages,
		"total":     total,
		"has_more":  pageData.HasMore,
	}
	if values.Get("summary") != "0" {
		summary, err := s.collectionSummaryData(r)
		if err != nil {
			s.internalError(w, err)
			return
		}
		result["stats"] = summary["stats"]
		result["facets"] = summary["facets"]
	}
	writeJSON(w, http.StatusOK, result)
}

// collectionItems builds the list/detail view for a set of posts. The list
// endpoint feeds a page, the authenticated detail endpoint feeds one post.
// includeBody adds the complete stored text; the lightweight list omits it.
func (s *Server) collectionItems(r *http.Request, postsArg []domain.ContentPost, includeBody bool) ([]collectionItemView, error) {
	posts := postsArg
	postIDs := make([]string, 0, len(posts))
	movieIDs := []string{}
	for _, post := range posts {
		postIDs = append(postIDs, post.ID)
	}
	resourcesByPost, err := s.App.Store.ResourcesForPosts(r.Context(), postIDs)
	if err != nil {
		return nil, err
	}
	for _, resources := range resourcesByPost {
		for _, resource := range resources {
			if resource.MovieID != "" {
				movieIDs = append(movieIDs, resource.MovieID)
			}
		}
	}
	moviesByID, err := s.App.Store.MoviesByIDs(r.Context(), movieIDs)
	if err != nil {
		return nil, err
	}
	items := make([]collectionItemView, 0, len(posts))
	for _, post := range posts {
		resources := resourcesByPost[post.ID]
		sourceName := collectionSourceName(post.SourceID)
		forumName, forumGroup, forumKind := collectionForumMetadata(post, sourceName)
		item := collectionItemView{
			Post:          post,
			SourceID:      post.SourceID,
			SourceName:    sourceName,
			ForumName:     forumName,
			Excerpt:       textExcerpt(post.BodyText, 280),
			ForumGroup:    forumGroup,
			ForumKind:     forumKind,
			ThreadType:    metadataString(post.Metadata, "thread_type"),
			Resources:     make([]resourceView, 0, len(resources)),
			ResourceTypes: []string{},
			ImageCount:    len(post.Images),
			SizeComplete:  len(resources) > 0,
		}
		if includeBody {
			item.Body = post.BodyText
		}
		item.SizeHint = sizeHintFromText(post.Title + " " + item.Excerpt)
		item.SearchText = strings.Join([]string{
			post.Title, post.Author, sourceName, item.ForumName, item.ThreadType, item.Excerpt,
		}, " ")
		typeSet := map[string]bool{}
		var movieID string
		for _, resource := range resources {
			item.Resources = append(item.Resources, resourceView{
				Resource:      resource,
				QBCapability:  delivery.Capability("qbittorrent", resource.AssetType),
				CD2Capability: cd2Capability(resource.AssetType),
			})
			if !typeSet[resource.AssetType] {
				typeSet[resource.AssetType] = true
				item.ResourceTypes = append(item.ResourceTypes, resource.AssetType)
			}
			if resource.SizeBytes > 0 {
				item.TotalSize += resource.SizeBytes
			} else {
				item.SizeComplete = false
			}
			if movieID == "" && resource.MovieID != "" {
				movieID = resource.MovieID
			}
		}
		if movieID != "" {
			item.Movie = moviesByID[movieID]
		}
		item.MovieStatus = collectionMovieState(item.Movie)
		items = append(items, item)
	}

	return items, nil
}

// collectionPostDetail is the authenticated on-demand read for the drawer. The
// list stays lightweight; opening one card fetches the complete stored post.
func (s *Server) collectionPostDetail(w http.ResponseWriter, r *http.Request) {
	post, err := s.App.Store.ContentPostByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "post_not_found", "collection post not found")
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	items, err := s.collectionItems(r, []domain.ContentPost{*post}, true)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if len(items) != 1 {
		s.internalError(w, errors.New("collection detail produced no item"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": items[0]})
}

func (s *Server) collectionSummary(w http.ResponseWriter, r *http.Request) {
	summary, err := s.collectionSummaryData(r)
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (s *Server) collectionSummaryData(r *http.Request) (map[string]any, error) {
	if cached, ok := s.cachedCollectionSummary(); ok {
		return cached, nil
	}
	// Single-flight the cold rebuild: the second caller waits here, then finds
	// the first caller's fresh entry instead of repeating the heavy aggregate.
	s.collectionSummaryCompute.Lock()
	defer s.collectionSummaryCompute.Unlock()
	if cached, ok := s.cachedCollectionSummary(); ok {
		return cached, nil
	}
	version := s.App.Store.CollectionVersion()
	summary, err := s.computeCollectionSummary(r)
	if err != nil {
		return nil, err
	}
	s.collectionSummaryMu.Lock()
	s.collectionSummaryCache = collectionSummaryCacheEntry{
		version: version, at: time.Now(), value: summary,
	}
	s.collectionSummaryMu.Unlock()
	return summary, nil
}

func (s *Server) cachedCollectionSummary() (map[string]any, bool) {
	version := s.App.Store.CollectionVersion()
	now := time.Now()
	s.collectionSummaryMu.Lock()
	defer s.collectionSummaryMu.Unlock()
	cached := s.collectionSummaryCache
	if cached.value != nil && cached.version == version && now.Sub(cached.at) < collectionSummaryTTL {
		return cached.value, true
	}
	return nil, false
}

// collectionSummaryTTL bounds staleness from writes this process did not see
// (for example a maintenance SQL session). Writes through the store bump the
// version and bypass the TTL.
const collectionSummaryTTL = 30 * time.Second

func (s *Server) computeCollectionSummary(r *http.Request) (map[string]any, error) {
	sourceIDs, sources := collectionSourceCatalog()
	stats, err := s.App.Store.CollectionStatsForSources(r.Context(), sourceIDs)
	if err != nil {
		return nil, err
	}
	facets, err := s.App.Store.CollectionForumFacets(r.Context(), sourceIDs)
	if err != nil {
		return nil, err
	}
	forumViews := make([]map[string]any, 0, len(facets))
	for _, facet := range facets {
		sourceName := collectionSourceName(facet.SourceID)
		group := sourceName
		name := facet.Name
		if facet.SourceID == sehuatang.SourceID {
			if forum, ok := sehuatang.ForumByID(facet.ForumID); ok {
				name = forum.Name
				group = forum.Group
			}
		}
		if name == "" {
			name = facet.ForumID
		}
		forumViews = append(forumViews, map[string]any{
			"source_id": facet.SourceID,
			"forum_id":  facet.ForumID,
			"name":      name,
			"group":     group,
			"posts":     facet.Posts,
		})
	}
	return map[string]any{
		"source":  sehuatang.SourceID,
		"sources": sources,
		"stats":   stats,
		"facets": map[string]any{
			"forums":         forumViews,
			"resource_types": []string{"magnet", "ed2k", "torrent_file", "subtitle_file", "archive_file", "image_file", "external_link"},
		},
	}, nil
}

func (s *Server) collectionImage(w http.ResponseWriter, r *http.Request) {
	rawURL := strings.TrimSpace(r.URL.Query().Get("url"))
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.Host == "" || parsed.User != nil || len(rawURL) > 4096 {
		writeError(w, http.StatusBadRequest, "invalid_image_url", "invalid image URL")
		return
	}
	owner, allowed, err := s.App.Store.FindCollectionImage(r.Context(), collectionSourceIDs(), rawURL)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if !allowed {
		writeError(w, http.StatusNotFound, "image_not_found", "image not found")
		return
	}
	settings := s.App.Integrations.Settings()
	headers := map[string]string{
		"User-Agent": collectionImageUserAgent,
		"Accept":     "image/avif,image/webp,image/apng,image/*,*/*;q=0.8",
	}
	if owner.SourceID == sehuatang.SourceID && strings.TrimSpace(settings.SehuatangBaseURL) != "" {
		headers["Referer"] = strings.TrimRight(settings.SehuatangBaseURL, "/") + "/"
	} else if referer := urlOrigin(owner.PostURL); referer != "" {
		headers["Referer"] = referer
	}
	if owner.SourceID == sehuatang.SourceID && sameSiteHost(rawURL, settings.SehuatangBaseURL) {
		if strings.TrimSpace(settings.SehuatangCookie) != "" {
			headers["Cookie"] = settings.SehuatangCookie
		}
	}
	response, err := s.App.Fetcher.Get(r.Context(), fetch.Request{
		SourceID: "cover",
		URL:      rawURL,
		Headers:  headers,
		Purpose:  "collection_image",
		NoCache:  true,
	})
	if err != nil {
		s.fetchOrInternalError(w, err)
		return
	}
	if response == nil || response.Status != http.StatusOK || len(response.Body) == 0 {
		writeError(w, http.StatusBadGateway, "image_fetch_failed", "image fetch failed")
		return
	}
	contentType := strings.ToLower(strings.TrimSpace(strings.Split(response.Header.Get("Content-Type"), ";")[0]))
	if !strings.HasPrefix(contentType, "image/") {
		writeError(w, http.StatusBadGateway, "image_invalid", "source returned a non-image response")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(response.Body)
}

const collectionImageUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) " +
	"AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

func sameSiteHost(rawURL, baseURL string) bool {
	target, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || target.Hostname() == "" {
		return false
	}
	base, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || base.Hostname() == "" {
		return false
	}
	canonical := func(host string) string {
		host = strings.ToLower(strings.TrimSuffix(host, "."))
		return strings.TrimPrefix(host, "www.")
	}
	baseHost := canonical(base.Hostname())
	targetHost := canonical(target.Hostname())
	if targetHost == baseHost {
		return true
	}
	if net.ParseIP(baseHost) != nil || !strings.Contains(baseHost, ".") {
		return false
	}
	return strings.HasSuffix(targetHost, "."+baseHost)
}

func collectionSourceCatalog() ([]string, []map[string]string) {
	ids := make([]string, 0, len(collectionSources))
	views := make([]map[string]string, 0, len(collectionSources))
	for _, source := range collectionSources {
		ids = append(ids, source.ID)
		views = append(views, map[string]string{"id": source.ID, "name": source.Name})
	}
	return ids, views
}

func collectionSourceIDs() []string {
	ids, _ := collectionSourceCatalog()
	return ids
}

func collectionSourceName(sourceID string) string {
	for _, source := range collectionSources {
		if source.ID == sourceID {
			return source.Name
		}
	}
	return sourceID
}

func collectionForumMetadata(post domain.ContentPost, sourceName string) (string, string, string) {
	if post.SourceID == sehuatang.SourceID {
		if forum, ok := sehuatang.ForumByID(post.ForumID); ok {
			return forum.Name, forum.Group, forum.Kind
		}
	}
	name := metadataString(post.Metadata, "forum_name")
	forumType := metadataString(post.Metadata, "forum_type")
	if name == "" {
		name = forumType
	}
	if name == "" {
		name = strings.TrimSpace(post.ForumID)
	}
	group := metadataString(post.Metadata, "forum_group")
	if group == "" {
		group = sourceName
	}
	kind := metadataString(post.Metadata, "forum_kind")
	if kind == "" && post.SourceID != sehuatang.SourceID {
		kind = "media"
	}
	return name, group, kind
}

func urlOrigin(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host + "/"
}

func textExcerpt(value string, limit int) string {
	value = strings.Join(strings.Fields(value), " ")
	if limit <= 0 {
		return value
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "…"
}

func metadataString(metadata map[string]any, key string) string {
	if metadata == nil {
		return ""
	}
	value, _ := metadata[key].(string)
	return strings.TrimSpace(value)
}

// collectionMovieState only reports whether a post is linked to a movie.
// Whether that movie still lacks metadata is left to the detail view; the
// pool no longer ranks or flags by metadata completeness.
func collectionMovieState(movie *domain.Movie) string {
	if movie == nil {
		return "unmatched"
	}
	return "matched"
}

var collectionSizeHintPattern = regexp.MustCompile(`(?i)([0-9]+(?:\.[0-9]+)?)\s*(TB|GB|MB|G|M)\b`)

func sizeHintFromText(value string) int64 {
	captures := collectionSizeHintPattern.FindStringSubmatch(value)
	if len(captures) != 3 {
		return 0
	}
	amount, err := strconv.ParseFloat(captures[1], 64)
	if err != nil || amount <= 0 {
		return 0
	}
	multipliers := map[string]float64{
		"B": 1, "M": 1 << 20, "MB": 1 << 20, "G": 1 << 30, "GB": 1 << 30, "TB": 1 << 40,
	}
	multiplier := multipliers[strings.ToUpper(captures[2])]
	if multiplier == 0 {
		return 0
	}
	return int64(amount * multiplier)
}
