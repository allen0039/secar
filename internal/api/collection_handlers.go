package api

import (
	"net/http"
	"strings"

	"mgb-light/internal/delivery"
	"mgb-light/internal/discovery/sehuatang"
	"mgb-light/internal/domain"
)

type collectionItemView struct {
	Post          domain.ContentPost `json:"post"`
	ForumName     string             `json:"forum_name,omitempty"`
	Excerpt       string             `json:"excerpt,omitempty"`
	Movie         *domain.Movie      `json:"movie,omitempty"`
	Resources     []resourceView     `json:"resources"`
	ResourceTypes []string           `json:"resource_types"`
	TotalSize     int64              `json:"total_size"`
	SizeComplete  bool               `json:"size_complete"`
}

func (s *Server) collectionResults(w http.ResponseWriter, r *http.Request) {
	const sourceID = sehuatang.SourceID
	limit := parseLimit(r.URL.Query().Get("limit"), 30, 100)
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
		item := collectionItemView{
			Post:          post,
			ForumName:     forumName(post.ForumID),
			Excerpt:       textExcerpt(post.BodyText, 280),
			Resources:     make([]resourceView, 0, len(resources)),
			ResourceTypes: []string{},
			SizeComplete:  len(resources) > 0,
		}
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
		items = append(items, item)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"source": sourceID,
		"stats":  stats,
		"items":  items,
	})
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
