package api

import (
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"mgb-light/internal/delivery"
	"mgb-light/internal/discovery/sehuatang"
	"mgb-light/internal/domain"
	"mgb-light/internal/fetch"
)

type collectionItemView struct {
	Post               domain.ContentPost `json:"post"`
	ForumName          string             `json:"forum_name,omitempty"`
	ForumGroup         string             `json:"forum_group,omitempty"`
	ForumKind          string             `json:"forum_kind,omitempty"`
	ThreadType         string             `json:"thread_type,omitempty"`
	Excerpt            string             `json:"excerpt,omitempty"`
	Movie              *domain.Movie      `json:"movie,omitempty"`
	MovieStatus        string             `json:"movie_status"`
	MovieMissingFields []string           `json:"movie_missing_fields,omitempty"`
	Resources          []resourceView     `json:"resources"`
	ResourceTypes      []string           `json:"resource_types"`
	ImageCount         int                `json:"image_count"`
	TotalSize          int64              `json:"total_size"`
	SizeHint           int64              `json:"size_hint,omitempty"`
	SizeComplete       bool               `json:"size_complete"`
	SearchText         string             `json:"search_text,omitempty"`
}

func (s *Server) collectionResults(w http.ResponseWriter, r *http.Request) {
	const sourceID = sehuatang.SourceID
	limit := parseLimit(r.URL.Query().Get("limit"), 100, 500)
	posts, err := s.App.Store.RecentContentPosts(r.Context(), sourceID, limit)
	if err != nil {
		s.internalError(w, err)
		return
	}
	stats, err := s.App.Store.CollectionStats(r.Context(), sourceID)
	if err != nil {
		s.internalError(w, err)
		return
	}

	items := make([]collectionItemView, 0, len(posts))
	movies := map[string]*domain.Movie{}
	for _, post := range posts {
		resources, err := s.App.Store.ResourcesForPost(r.Context(), post.ID)
		if err != nil {
			s.internalError(w, err)
			return
		}
		forum, _ := sehuatang.ForumByID(post.ForumID)
		item := collectionItemView{
			Post:          post,
			ForumName:     forumName(post.ForumID),
			Excerpt:       textExcerpt(post.BodyText, 280),
			ForumGroup:    forum.Group,
			ForumKind:     forum.Kind,
			ThreadType:    metadataString(post.Metadata, "thread_type"),
			Resources:     make([]resourceView, 0, len(resources)),
			ResourceTypes: []string{},
			ImageCount:    len(post.Images),
			SizeComplete:  len(resources) > 0,
		}
		item.SizeHint = sizeHintFromText(post.Title + " " + item.Excerpt)
		item.SearchText = strings.Join([]string{
			post.Title, post.Author, item.ForumName, item.ThreadType, item.Excerpt,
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
			movie, ok := movies[movieID]
			if !ok {
				if loaded, loadErr := s.App.Store.MovieByID(r.Context(), movieID); loadErr == nil {
					movie = loaded
					movies[movieID] = loaded
				} else {
					movies[movieID] = nil
				}
			}
			item.Movie = movie
		}
		item.MovieStatus, item.MovieMissingFields = collectionMovieState(item.Movie)
		items = append(items, item)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"source": sourceID,
		"stats":  stats,
		"items":  items,
	})
}

func (s *Server) collectionImage(w http.ResponseWriter, r *http.Request) {
	rawURL := strings.TrimSpace(r.URL.Query().Get("url"))
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.Host == "" || parsed.User != nil || len(rawURL) > 4096 {
		writeError(w, http.StatusBadRequest, "invalid_image_url", "invalid image URL")
		return
	}
	allowed, err := s.App.Store.SourceImageCaptured(r.Context(), sehuatang.SourceID, rawURL)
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
	if strings.TrimSpace(settings.SehuatangBaseURL) != "" {
		headers["Referer"] = strings.TrimRight(settings.SehuatangBaseURL, "/") + "/"
	}
	if sameSiteHost(rawURL, settings.SehuatangBaseURL) {
		if strings.TrimSpace(settings.SehuatangCookie) != "" {
			headers["Cookie"] = settings.SehuatangCookie
		}
	}
	response, err := s.App.Fetcher.Get(r.Context(), fetch.Request{
		SourceID: "cover",
		URL:      rawURL,
		Headers:  headers,
		Purpose:  "sehuatang_image",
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

func forumName(forumID string) string {
	forumID = strings.TrimSpace(forumID)
	if forumID == "" {
		return ""
	}
	return sehuatang.ForumName(forumID)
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

func collectionMovieState(movie *domain.Movie) (string, []string) {
	if movie == nil {
		return "unmatched", nil
	}
	missing := make([]string, 0, 3)
	if strings.TrimSpace(movie.CoverURL) == "" {
		missing = append(missing, "封面")
	}
	if strings.TrimSpace(movie.Description) == "" {
		missing = append(missing, "简介")
	}
	if len(movie.Performers) == 0 {
		missing = append(missing, "女优")
	}
	if len(missing) > 0 {
		return "incomplete", missing
	}
	return "matched", nil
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
