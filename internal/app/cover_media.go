package app

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"mgb-light/internal/cover"
	"mgb-light/internal/discovery/javdbapi"
	"mgb-light/internal/discovery/javdbguard"
	"mgb-light/internal/domain"
)

// ErrCoverUnavailable reports that no registered candidate could be fetched.
// The original candidate records and the saved selection are left untouched.
var ErrCoverUnavailable = errors.New("cover unavailable")

// maxCoverAttempts bounds how many candidates one request may try. Each attempt
// has its own upstream timeout, so a movie with many broken sources still
// answers in bounded time.
const maxCoverAttempts = 4

type CoverCandidateView struct {
	ID           string    `json:"id"`
	Source       string    `json:"source"`
	SourceLabel  string    `json:"source_label"`
	Status       string    `json:"status"`
	Width        int       `json:"width,omitempty"`
	Height       int       `json:"height,omitempty"`
	ThumbnailURL string    `json:"thumbnail_url"`
	OriginalURL  string    `json:"original_url"`
	ManualOnly   bool      `json:"manual_only,omitempty"`
	Current      bool      `json:"current"`
	Selected     bool      `json:"selected"`
	RegisteredAt time.Time `json:"registered_at,omitempty"`
}

type CoverSelectionView struct {
	MovieID          string               `json:"movie_id"`
	Version          int64                `json:"version"`
	Selection        string               `json:"selection"`
	Manual           bool                 `json:"manual"`
	SavedCandidateID string               `json:"saved_candidate_id,omitempty"`
	SavedSource      string               `json:"saved_source,omitempty"`
	SavedSourceLabel string               `json:"saved_source_label,omitempty"`
	DisplayCandidate string               `json:"display_candidate_id,omitempty"`
	DisplaySource    string               `json:"display_source,omitempty"`
	DisplayLabel     string               `json:"display_source_label,omitempty"`
	DisplayStatus    string               `json:"display_status"`
	DisplayURL       string               `json:"display_url"`
	LocalCover       bool                 `json:"local_cover,omitempty"`
	Candidates       []CoverCandidateView `json:"candidates"`
}

type CoverMedia struct {
	Data        []byte
	ContentType string
	Source      string
	SourceLabel string
	CandidateID string
	Width       int
	Height      int
	Fallback    bool
	Selected    string
	FromCache   bool
}

// firstCollectionImage returns the first usable image from a collected post so
// a newly created movie starts with the same imported cover as the post.
func firstCollectionImage(post domain.ContentPost) string {
	for _, raw := range post.Images {
		raw = strings.TrimSpace(raw)
		if raw != "" && cover.ValidateCoverURL(raw) == nil {
			return raw
		}
	}
	return ""
}

// registerCollectionCover keeps a collected Sehuatang/x1080 image as an import
// candidate for a movie that already existed, without touching its primary or
// manually selected cover.
func (a *App) registerCollectionCover(ctx context.Context, movieID string, post domain.ContentPost) {
	rawURL := firstCollectionImage(post)
	if rawURL == "" {
		return
	}
	source := strings.ToLower(strings.TrimSpace(post.SourceID))
	if source == "" {
		source = "collection"
	}
	referer := ""
	if parsed, err := url.Parse(strings.TrimSpace(post.URL)); err == nil &&
		(parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" {
		referer = parsed.Scheme + "://" + parsed.Host + "/"
	}
	_, _ = a.Store.RegisterMovieCoverCandidate(ctx, movieID, domain.CoverCandidate{
		Source: source, URL: rawURL, Referer: referer, Origin: "import",
	})
}

// MovieCoverCandidates returns the provenance list and the saved/display
// distinction. Opening this view never persists a preview choice.
func (a *App) MovieCoverCandidates(ctx context.Context, movieID string) (*CoverSelectionView, error) {
	movie, err := a.Store.MovieByID(ctx, movieID)
	if err != nil {
		return nil, err
	}
	candidates, err := a.ensureCoverCandidates(ctx, *movie, true)
	if err != nil {
		return nil, err
	}
	state, err := a.Store.MovieCoverState(ctx, movie.ID)
	if err != nil {
		return nil, err
	}
	return a.coverSelectionView(*movie, candidates, state), nil
}

// coverSelectionView renders the saved selection separately from the image the
// proxy can currently serve. When the saved candidate is known to have failed,
// the display falls back to the next automatic candidate without rewriting the
// manual choice.
func (a *App) coverSelectionView(movie domain.Movie, candidates []domain.CoverCandidate, state domain.CoverState) *CoverSelectionView {
	view := &CoverSelectionView{
		MovieID: movie.ID, Version: state.Version,
		Selection: "auto", Manual: stateManual(state),
		Candidates: []CoverCandidateView{},
	}
	if view.Manual {
		view.Selection = "manual"
	}
	if strings.HasPrefix(strings.TrimSpace(movie.CoverURL), "/covers/") {
		view.LocalCover = true
	}
	if len(candidates) == 0 {
		view.DisplayStatus = "empty"
		if view.LocalCover {
			view.DisplayURL = movie.CoverURL
			view.DisplaySource = "unknown"
			view.DisplayLabel = cover.SourceLabel("unknown")
			view.DisplayStatus = "local"
		}
		return view
	}
	ordered := orderCoverCandidates(candidates, state)
	var selected, display *domain.CoverCandidate
	if len(ordered) > 0 {
		selected = &ordered[0]
		display = selected
		for index := range ordered {
			candidate := ordered[index]
			status, _ := a.CoverProxy.Status(movie.ID, candidate.ID)
			if status != "failed" {
				display = &ordered[index]
				break
			}
		}
	}
	if display == nil {
		// Only manual-only candidates (screenshots) exist. None of them may be
		// chosen automatically, so show the placeholder until the operator picks
		// one explicitly.
		view.DisplayStatus = "empty"
		if view.LocalCover {
			view.DisplayURL = movie.CoverURL
			view.DisplaySource = "unknown"
			view.DisplayLabel = cover.SourceLabel("unknown")
			view.DisplayStatus = "local"
		}
	} else {
		status, _ := a.CoverProxy.Status(movie.ID, display.ID)
		view.DisplayCandidate = display.ID
		view.DisplaySource = display.Source
		view.DisplayLabel = cover.SourceLabel(display.Source)
		view.DisplayStatus = status
		view.DisplayURL = coverProxyPath(movie.ID, "", state.Version)
		view.SavedCandidateID = selected.ID
		view.SavedSource = selected.Source
		view.SavedSourceLabel = cover.SourceLabel(selected.Source)
	}
	for _, candidate := range candidates {
		itemStatus, itemMeta := a.CoverProxy.Status(movie.ID, candidate.ID)
		width, height := candidate.Width, candidate.Height
		if width <= 0 && itemMeta.Width > 0 {
			width, height = itemMeta.Width, itemMeta.Height
		}
		if itemStatus == "unknown" && candidate.Width > 0 {
			itemStatus = "ready"
		}
		view.Candidates = append(view.Candidates, CoverCandidateView{
			ID: candidate.ID, Source: candidate.Source,
			SourceLabel: cover.SourceLabel(candidate.Source), Status: itemStatus,
			Width: width, Height: height,
			ThumbnailURL: coverProxyPath(movie.ID, candidate.ID, state.Version),
			OriginalURL:  coverProxyPath(movie.ID, candidate.ID, state.Version),
			ManualOnly:   candidate.ManualOnly,
			Current:      display != nil && candidate.ID == display.ID,
			Selected:     selected != nil && candidate.ID == selected.ID,
			RegisteredAt: candidate.CreatedAt,
		})
	}
	return view
}

// SelectMovieCover pins one registered candidate belonging to this movie.
func (a *App) SelectMovieCover(ctx context.Context, movieID, candidateID string) (*CoverSelectionView, error) {
	movie, err := a.Store.MovieByID(ctx, movieID)
	if err != nil {
		return nil, err
	}
	if _, err := a.Store.MovieCoverCandidate(ctx, movie.ID, candidateID); err != nil {
		return nil, err
	}
	if _, err := a.Store.SetMovieCoverManual(ctx, movie.ID, candidateID); err != nil {
		return nil, err
	}
	return a.MovieCoverCandidates(ctx, movie.ID)
}

// RestoreAutomaticCover clears the manual pin and returns to precedence order.
func (a *App) RestoreAutomaticCover(ctx context.Context, movieID string) (*CoverSelectionView, error) {
	movie, err := a.Store.MovieByID(ctx, movieID)
	if err != nil {
		return nil, err
	}
	if _, err := a.Store.ClearMovieCoverManual(ctx, movie.ID); err != nil {
		return nil, err
	}
	return a.MovieCoverCandidates(ctx, movie.ID)
}

// ServeMovieCover resolves one registered candidate and returns validated
// image bytes. The client never supplies a URL, only a candidate id.
func (a *App) ServeMovieCover(ctx context.Context, movieID, candidateID string) (*CoverMedia, error) {
	movie, err := a.Store.MovieByID(ctx, movieID)
	if err != nil {
		return nil, err
	}
	candidates, err := a.ensureCoverCandidates(ctx, *movie, false)
	if err != nil {
		return nil, err
	}
	state, err := a.Store.MovieCoverState(ctx, movie.ID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(candidateID) != "" {
		candidate, err := a.Store.MovieCoverCandidate(ctx, movie.ID, candidateID)
		if err != nil {
			return nil, err
		}
		return a.fetchCoverCandidate(ctx, movie.ID, *candidate, false)
	}
	if len(candidates) == 0 {
		if media, ok := a.localCoverMedia(*movie); ok {
			return media, nil
		}
		return nil, ErrCoverUnavailable
	}
	ordered := orderCoverCandidates(candidates, state)
	if len(ordered) == 0 {
		// Every candidate is manual-only and none has been chosen explicitly.
		if media, ok := a.localCoverMedia(*movie); ok {
			return media, nil
		}
		return nil, ErrCoverUnavailable
	}
	selectedID := ordered[0].ID
	var lastErr error
	for index := range ordered {
		if index >= maxCoverAttempts {
			break
		}
		candidate := ordered[index]
		media, fetchErr := a.fetchCoverCandidate(ctx, movie.ID, candidate, candidate.ID != selectedID)
		if fetchErr == nil {
			return media, nil
		}
		lastErr = fetchErr
	}
	if media, ok := a.localCoverMedia(*movie); ok {
		media.Fallback = true
		return media, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, ErrCoverUnavailable
}

func (a *App) fetchCoverCandidate(ctx context.Context, movieID string, candidate domain.CoverCandidate, fallback bool) (*CoverMedia, error) {
	result, err := a.CoverProxy.Fetch(ctx, movieID, candidate.ID, candidate.Source, candidate.URL, candidate.Referer)
	if err != nil {
		return nil, err
	}
	return &CoverMedia{
		Data: result.Data, ContentType: result.ContentType,
		Source: candidate.Source, SourceLabel: cover.SourceLabel(candidate.Source),
		CandidateID: candidate.ID, Width: result.Width, Height: result.Height,
		Fallback: fallback, FromCache: result.FromCache,
	}, nil
}

func stateManual(state domain.CoverState) bool {
	return strings.TrimSpace(state.ManualCandidateID) != ""
}

func coverProxyPath(movieID, candidateID string, version int64) string {
	path := "/api/movies/" + url.PathEscape(movieID) + "/cover"
	query := url.Values{}
	if strings.TrimSpace(candidateID) != "" {
		query.Set("candidate", candidateID)
	}
	if version > 0 {
		query.Set("v", strconvFormatInt(version))
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	return path
}

func strconvFormatInt(value int64) string {
	return strconv.FormatInt(value, 10)
}

// orderCoverCandidates returns manual selection first, then automatic
// precedence. Manual-only screenshot candidates are never selected
// automatically.
func orderCoverCandidates(candidates []domain.CoverCandidate, state domain.CoverState) []domain.CoverCandidate {
	ordered := make([]domain.CoverCandidate, len(candidates))
	copy(ordered, candidates)
	sort.SliceStable(ordered, func(i, j int) bool {
		left, right := ordered[i], ordered[j]
		if left.ID == state.ManualCandidateID {
			return true
		}
		if right.ID == state.ManualCandidateID {
			return false
		}
		leftTier, rightTier := cover.SourceTier(left.Source), cover.SourceTier(right.Source)
		if leftTier != rightTier {
			return leftTier > rightTier
		}
		return left.CreatedAt.After(right.CreatedAt)
	})
	out := make([]domain.CoverCandidate, 0, len(ordered))
	for _, candidate := range ordered {
		if candidate.ManualOnly && candidate.ID != state.ManualCandidateID {
			continue
		}
		out = append(out, candidate)
	}
	return out
}

func (a *App) ensureCoverCandidates(ctx context.Context, movie domain.Movie, withScreenshots bool) ([]domain.CoverCandidate, error) {
	candidates, err := a.Store.MovieCoverCandidates(ctx, movie.ID)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		if candidate, ok := a.legacyCoverCandidate(movie); ok {
			if _, err := a.Store.RegisterMovieCoverCandidate(ctx, movie.ID, candidate); err != nil {
				return nil, err
			}
			candidates, err = a.Store.MovieCoverCandidates(ctx, movie.ID)
			if err != nil {
				return nil, err
			}
		}
	}
	if withScreenshots {
		registered, err := a.registerScreenshotCandidates(ctx, movie, candidates)
		if err != nil {
			return nil, err
		}
		if registered {
			candidates, err = a.Store.MovieCoverCandidates(ctx, movie.ID)
			if err != nil {
				return nil, err
			}
		}
	}
	return candidates, nil
}

func (a *App) legacyCoverCandidate(movie domain.Movie) (domain.CoverCandidate, bool) {
	rawURL := strings.TrimSpace(movie.CoverURL)
	if cover.ValidateCoverURL(rawURL) != nil {
		return domain.CoverCandidate{}, false
	}
	source := coverSourceFromMovie(movie)
	referer := ""
	if parsed, err := url.Parse(strings.TrimSpace(movie.URL)); err == nil &&
		(parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" {
		referer = parsed.Scheme + "://" + parsed.Host + "/"
	}
	return domain.CoverCandidate{
		Source: source, URL: rawURL, Referer: referer, Origin: "legacy",
	}, true
}

func coverSourceFromMovie(movie domain.Movie) string {
	for _, value := range []string{
		metadataNestedString(movie.Metadata, "field_authorship", "cover_url"),
		movie.SourceID,
		metadataNestedString(movie.Metadata, "import", "source_site"),
		metadataNestedString(movie.Metadata, "import_source_site"),
	} {
		normalized := strings.ToLower(strings.TrimSpace(value))
		switch normalized {
		case "avbase":
			return "avfan"
		case "javdbapi":
			return "javdb"
		case "", "legacy", "unknown":
			continue
		default:
			return normalized
		}
	}
	return "unknown"
}

func metadataNestedString(metadata map[string]any, path ...string) string {
	var current any = metadata
	for _, key := range path {
		object, ok := current.(map[string]any)
		if !ok {
			return ""
		}
		current = object[key]
	}
	if text, ok := current.(string); ok {
		return text
	}
	return ""
}

func (a *App) registerScreenshotCandidates(ctx context.Context, movie domain.Movie, candidates []domain.CoverCandidate) (bool, error) {
	for _, candidate := range candidates {
		if candidate.Source == "screenshot" {
			return false, nil
		}
	}
	urls := metadataStringList(movie.Metadata, "screenshots")
	resources, err := a.Store.ResourcesForMovie(ctx, movie.ID)
	if err == nil {
		for _, resource := range resources {
			urls = append(urls, metadataStringList(resource.Metadata, "import", "screenshots")...)
		}
	}
	registered := false
	seen := map[string]bool{}
	count := 0
	referer := ""
	if parsed, err := url.Parse(strings.TrimSpace(movie.URL)); err == nil &&
		(parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" {
		referer = parsed.Scheme + "://" + parsed.Host + "/"
	}
	for _, rawURL := range urls {
		rawURL = strings.TrimSpace(rawURL)
		if rawURL == "" || seen[rawURL] || cover.ValidateCoverURL(rawURL) != nil {
			continue
		}
		seen[rawURL] = true
		if _, err := a.Store.RegisterMovieCoverCandidate(ctx, movie.ID, domain.CoverCandidate{
			Source: "screenshot", URL: rawURL, Referer: referer,
			Origin: "manual", ManualOnly: true,
		}); err != nil {
			return registered, err
		}
		registered = true
		count++
		if count >= 8 {
			break
		}
	}
	return registered, nil
}

func (a *App) localCoverMedia(movie domain.Movie) (*CoverMedia, bool) {
	raw := strings.TrimSpace(movie.CoverURL)
	if !strings.HasPrefix(raw, "/covers/") {
		return nil, false
	}
	name := strings.TrimPrefix(raw, "/covers/")
	if name == "" || strings.ContainsAny(name, `/\\`) || strings.Contains(name, "..") {
		return nil, false
	}
	path := filepath.Join(a.Config.App.DataDir, "covers", name)
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	return &CoverMedia{
		Data: data, ContentType: "image/jpeg", Source: "unknown",
		SourceLabel: cover.SourceLabel("unknown"), Selected: "local",
	}, true
}

// coverRequestHeaders sends a page referer and only same-site credentials.
func (a *App) coverRequestHeaders(source, referer, rawURL string) map[string]string {
	settings := a.Integrations.Settings()
	baseURL := strings.TrimSpace(referer)
	cookie := ""
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "avfan", "avbase":
		if strings.TrimSpace(settings.AVFanBaseURL) != "" {
			baseURL = strings.TrimRight(settings.AVFanBaseURL, "/") + "/"
		}
		cookie = settings.AVFanCookie
	case "javdb", "javdbapi":
		if strings.TrimSpace(settings.JavDBBaseURL) != "" {
			baseURL = strings.TrimRight(settings.JavDBBaseURL, "/") + "/"
		}
		cookie = settings.JavDBCookie
	case "sehuatang":
		if strings.TrimSpace(settings.SehuatangBaseURL) != "" {
			baseURL = strings.TrimRight(settings.SehuatangBaseURL, "/") + "/"
		}
		cookie = settings.SehuatangCookie
	}
	headers := map[string]string{}
	if strings.TrimSpace(baseURL) != "" {
		headers["Referer"] = baseURL
	}
	if strings.TrimSpace(cookie) != "" && sameOriginHost(rawURL, baseURL) {
		headers["Cookie"] = cookie
	}
	return headers
}

func sameOriginHost(rawURL, baseURL string) bool {
	target, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || target.Hostname() == "" {
		return false
	}
	base, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || base.Hostname() == "" {
		return false
	}
	canonical := func(host string) string {
		host = strings.ToLower(strings.TrimPrefix(host, "www."))
		return host
	}
	return canonical(target.Hostname()) == canonical(base.Hostname())
}

// repairCoverCandidates records the existing cover and asks JavDB for one
// fill-only candidate when available. Existing manual choices are never
// changed and no generated or screenshot image is accepted automatically.
func (a *App) repairCoverCandidates(ctx context.Context, movie *domain.Movie, javdbBudget *int) (*CoverMedia, error) {
	if _, err := a.ensureCoverCandidates(ctx, *movie, false); err != nil {
		return nil, err
	}
	candidates, err := a.Store.MovieCoverCandidates(ctx, movie.ID)
	if err != nil {
		return nil, err
	}
	hasAVFan := false
	for _, candidate := range candidates {
		if cover.SourceTier(candidate.Source) >= cover.SourceTier("avfan") {
			hasAVFan = true
		}
	}
	if !hasAVFan && movie.NormalizedCode != "" && javdbBudget != nil && *javdbBudget > 0 {
		settings := a.effectiveJavDBSettings()
		if settings.JavDBEnabled && settings.JavDBMetadata {
			*javdbBudget = *javdbBudget - 1
			candidate, provider, jErr := a.javdbCandidate(ctx, *movie, movie.ID)
			if jErr != nil {
				var guardErr *javdbguard.GuardError
				if errors.As(jErr, &guardErr) || errors.Is(jErr, javdbapi.ErrBlocked) {
					*javdbBudget = 0
				}
			} else if candidate != nil && strings.TrimSpace(candidate.CoverURL) != "" {
				source := provider
				if strings.EqualFold(provider, javdbapi.SourceID) {
					source = "javdb"
				}
				if _, err := a.Store.RegisterMovieCoverCandidate(ctx, movie.ID, domain.CoverCandidate{
					Source: source, URL: strings.TrimSpace(candidate.CoverURL), Origin: "auto",
				}); err != nil {
					return nil, err
				}
				candidates, err = a.Store.MovieCoverCandidates(ctx, movie.ID)
				if err != nil {
					return nil, err
				}
			}
		}
	}
	if len(candidates) == 0 {
		return nil, ErrCoverUnavailable
	}
	state, err := a.Store.MovieCoverState(ctx, movie.ID)
	if err != nil {
		return nil, err
	}
	ordered := orderCoverCandidates(candidates, state)
	var lastErr error
	for index := range ordered {
		if index >= maxCoverAttempts {
			break
		}
		media, fetchErr := a.fetchCoverCandidate(ctx, movie.ID, ordered[index], index > 0)
		if fetchErr == nil {
			return media, nil
		}
		lastErr = fetchErr
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, ErrCoverUnavailable
}
