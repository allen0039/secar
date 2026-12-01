package api

import (
	"net/http"
)

func (s *Server) scrapeStats(w http.ResponseWriter, r *http.Request) {
	stats, err := s.App.Store.ScrapeStats(r.Context())
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) unscrapedMovies(w http.ResponseWriter, r *http.Request) {
	movies, err := s.App.Store.UnscrapedMovies(r.Context(),
		parseLimit(r.URL.Query().Get("limit"), 100, 500))
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"movies": movies})
}
