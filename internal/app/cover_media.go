package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"mgb-light/internal/cover"
	"mgb-light/internal/covermeta"
	"mgb-light/internal/discovery/javdbapi"
	"mgb-light/internal/discovery/javdbguard"
	"mgb-light/internal/domain"
	"mgb-light/internal/store"
)

// ErrCoverUnavailable reports that no registered candidate could be fetched.
// The original candidate records and the saved selection are left untouched.
var ErrCoverUnavailable = errors.New("cover unavailable")

// ErrCoverCandidateUnusable reports that an explicit selection named a
// candidate whose image could not be validated. Saving it would leave the
// movie pointing at a broken image, so the previous choice stays in place.
var ErrCoverCandidateUnusable = errors.New("cover candidate is not usable")

const (
	// maxCoverAttempts bounds how many candidates one request may try. Each
	// attempt has its own upstream timeout, so a movie with many broken sources
	// still answers in bounded time.
	maxCoverAttempts = 4
	// maxCoverCardFallbacks bounds the extra per-card URLs in the list batch
	// response. The response is read by every visible card, so it stays small.
	maxCoverCardFallbacks = 3
	// coverRequestBudget bounds the whole request, including waiting for a
	// download slot, the candidate attempts and any local fallback. Without it a
	// queue of slow upstreams could hold an HTTP handler far longer than one
	// upstream timeout.
	coverRequestBudget = 30 * time.Second
)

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

// MovieCoverCard is the minimal cover resolution a list card needs. The list
// API resolves all visible cards in one query so opening a page cannot turn
// into three database round-trips per poster.
type MovieCoverCard struct {
	MovieID     string   `json:"movie_id"`
	CandidateID string   `json:"candidate_id,omitempty"`
	Source      string   `json:"source,omitempty"`
	SourceLabel string   `json:"source_label,omitempty"`
	Status      string   `json:"status"`
	Version     int64    `json:"version,omitempty"`
	URL         string   `json:"url,omitempty"`
	Fallbacks   []string `json:"fallbacks,omitempty"`
	Local       bool     `json:"local,omitempty"`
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
	source := covermeta.NormalizeSource(post.SourceID)
	if source == "unknown" || covermeta.ImporterSource(source) {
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
// distinction. It is deliberately read-only: opening the detail page or the
// candidate panel must not create rows, not even for an older movie whose
// cover predates the candidate table. A traceable legacy or screenshot URL is
// offered as a transient candidate; only an explicit confirmation persists it.
func (a *App) MovieCoverCandidates(ctx context.Context, movieID string) (*CoverSelectionView, error) {
	snapshot, err := a.Store.MovieCoverSnapshot(ctx, movieID)
	if err != nil {
		return nil, err
	}
	candidates := a.coverCandidates(ctx, snapshot, true)
	return a.coverSelectionView(snapshot, candidates), nil
}

// coverCandidates merges registered rows with the traceable URLs that are not
// persisted yet: the movie's own cover_url (a legacy record) and, when the
// panel asks, its screenshots. Merging is done by ID and URL so a legacy value
// that is already covered by an import row is not offered twice.
func (a *App) coverCandidates(ctx context.Context, snapshot *store.CoverSnapshot, withScreenshots bool) []domain.CoverCandidate {
	if snapshot == nil {
		return nil
	}
	candidates := dedupeCoverCandidates(snapshot.Candidates, snapshot.State.ManualCandidateID)
	seenID := make(map[string]bool, len(candidates))
	seenURL := make(map[string]bool, len(candidates))
	for _, candidate := range candidates {
		seenID[candidate.ID] = true
		seenURL[candidate.URL] = true
	}
	add := func(source, rawURL, referer, origin string, manualOnly bool) {
		rawURL = strings.TrimSpace(rawURL)
		if rawURL == "" || cover.ValidateCoverURL(rawURL) != nil || seenURL[rawURL] {
			return
		}
		candidate := domain.CoverCandidate{
			ID: cover.CandidateID(source, rawURL), MovieID: snapshot.MovieID,
			Source: source, URL: rawURL, Referer: referer,
			Origin: origin, ManualOnly: manualOnly,
		}
		if seenID[candidate.ID] {
			return
		}
		seenID[candidate.ID] = true
		seenURL[rawURL] = true
		candidates = append(candidates, candidate)
	}
	add(snapshot.Source, snapshot.CoverURL, snapshot.Referer, "legacy", false)
	if withScreenshots {
		for _, rawURL := range a.movieScreenshotURLs(ctx, snapshot.MovieID, snapshot.Metadata) {
			add("screenshot", rawURL, snapshot.Referer, "manual", true)
		}
	}
	return candidates
}

// dedupeCoverCandidates collapses stored rows that point at the same image.
// A legacy row recorded under the import pipeline name and a newer row under
// the real site can describe one URL; the panel should list it once. The saved
// manual candidate is always kept, even when another row for the same URL has a
// more specific source.
func dedupeCoverCandidates(stored []domain.CoverCandidate, manualID string) []domain.CoverCandidate {
	best := make(map[string]domain.CoverCandidate, len(stored))
	order := make([]string, 0, len(stored))
	for _, candidate := range stored {
		previous, ok := best[candidate.URL]
		if !ok {
			order = append(order, candidate.URL)
			best[candidate.URL] = candidate
			continue
		}
		if previous.ID == manualID {
			continue
		}
		if candidate.ID == manualID || betterCoverCandidate(candidate, previous) {
			best[candidate.URL] = candidate
		}
	}
	out := make([]domain.CoverCandidate, 0, len(order))
	for _, rawURL := range order {
		out = append(out, best[rawURL])
	}
	return out
}

func betterCoverCandidate(candidate, previous domain.CoverCandidate) bool {
	candidateTier, previousTier := cover.SourceTier(candidate.Source), cover.SourceTier(previous.Source)
	if candidateTier != previousTier {
		return candidateTier > previousTier
	}
	if !candidate.CreatedAt.Equal(previous.CreatedAt) {
		return candidate.CreatedAt.After(previous.CreatedAt)
	}
	return candidate.ID > previous.ID
}

// bounded to the same small set the manual picker has always shown.
func (a *App) movieScreenshotURLs(ctx context.Context, movieID string, metadata map[string]any) []string {
	urls := metadataStringList(metadata, "screenshots")
	resources, err := a.Store.ResourcesForMovie(ctx, movieID)
	if err == nil {
		for _, resource := range resources {
			urls = append(urls, metadataStringList(resource.Metadata, "import", "screenshots")...)
		}
	}
	out := make([]string, 0, len(urls))
	seen := map[string]bool{}
	for _, rawURL := range urls {
		rawURL = strings.TrimSpace(rawURL)
		if rawURL == "" || seen[rawURL] || cover.ValidateCoverURL(rawURL) != nil {
			continue
		}
		seen[rawURL] = true
		out = append(out, rawURL)
		if len(out) >= 8 {
			break
		}
	}
	return out
}

// coverSelectionView renders the saved selection separately from the image the
// proxy can currently serve. When the saved candidate is known to have failed,
// the display falls back to the next automatic candidate without rewriting the
// manual choice.
func (a *App) coverSelectionView(snapshot *store.CoverSnapshot, candidates []domain.CoverCandidate) *CoverSelectionView {
	view := &CoverSelectionView{
		MovieID: snapshot.MovieID, Version: snapshot.State.Version,
		Selection: "auto", Manual: stateManual(snapshot.State),
		Candidates: []CoverCandidateView{},
	}
	if view.Manual {
		view.Selection = "manual"
	}
	if strings.HasPrefix(strings.TrimSpace(snapshot.CoverURL), "/covers/") {
		view.LocalCover = true
	}
	ordered := a.orderCoverCandidates(snapshot, candidates)
	var selected, display *domain.CoverCandidate
	if len(ordered) > 0 {
		selected = &ordered[0]
		display = selected
		for index := range ordered {
			status, _ := a.CoverProxy.Status(snapshot.MovieID, ordered[index].ID)
			if status != "failed" {
				display = &ordered[index]
				break
			}
		}
	}
	if display == nil {
		// Nothing may be chosen automatically (only manual-only screenshots),
		// or every automatic candidate is disabled or has failed.
		view.DisplayStatus = "empty"
		if view.LocalCover {
			view.DisplayURL = snapshot.CoverURL
			view.DisplaySource = "unknown"
			view.DisplayLabel = cover.SourceLabel("unknown")
			view.DisplayStatus = "local"
		}
	} else {
		status, _ := a.CoverProxy.Status(snapshot.MovieID, display.ID)
		view.DisplaySource = display.Source
		view.DisplayLabel = cover.SourceLabel(display.Source)
		view.DisplayStatus = status
		// The no-candidate form lets the server apply the same precedence and
		// fallback the view describes; the response headers then report the
		// candidate that actually produced the bytes.
		view.DisplayURL = coverProxyPath(snapshot.MovieID, "", snapshot.State.Version, false)
		view.SavedCandidateID = selected.ID
		view.SavedSource = selected.Source
		view.SavedSourceLabel = cover.SourceLabel(selected.Source)
	}
	for _, candidate := range candidates {
		itemStatus, itemMeta := a.CoverProxy.Status(snapshot.MovieID, candidate.ID)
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
			ThumbnailURL: coverProxyPath(snapshot.MovieID, candidate.ID, snapshot.State.Version, false),
			OriginalURL:  coverProxyPath(snapshot.MovieID, candidate.ID, snapshot.State.Version, false),
			ManualOnly:   candidate.ManualOnly,
			Current:      display != nil && candidate.ID == display.ID,
			Selected:     selected != nil && candidate.ID == selected.ID,
			RegisteredAt: candidate.CreatedAt,
		})
	}
	return view
}

// MovieCoverCards resolves list-card posters in a single batch. It is
// read-only and never registers a legacy or screenshot URL; a card without a
// usable candidate simply receives no image.
func (a *App) MovieCoverCards(ctx context.Context, movieIDs []string) (map[string]MovieCoverCard, error) {
	snapshots, err := a.Store.MovieCoverSnapshots(ctx, movieIDs)
	if err != nil {
		return nil, err
	}
	cards := make(map[string]MovieCoverCard, len(snapshots))
	for movieID, snapshot := range snapshots {
		candidates := a.coverCandidates(ctx, snapshot, false)
		ordered := a.orderCoverCandidates(snapshot, candidates)
		card := MovieCoverCard{MovieID: movieID, Version: snapshot.State.Version, Status: "empty"}
		if len(ordered) == 0 {
			if strings.HasPrefix(strings.TrimSpace(snapshot.CoverURL), "/covers/") {
				card.Status = "local"
				card.Local = true
				card.URL = coverProxyPath(movieID, "", snapshot.State.Version, false)
			}
			cards[movieID] = card
			continue
		}
		chosen := ordered[0]
		chosenStatus, _ := a.CoverProxy.Status(movieID, chosen.ID)
		for _, candidate := range ordered {
			status, _ := a.CoverProxy.Status(movieID, candidate.ID)
			if status != "failed" {
				chosen, chosenStatus = candidate, status
				break
			}
		}
		card.CandidateID = chosen.ID
		card.Source = chosen.Source
		card.SourceLabel = cover.SourceLabel(chosen.Source)
		card.Status = chosenStatus
		card.URL = coverProxyPath(movieID, chosen.ID, snapshot.State.Version, true)
		// Give the browser a bounded list of other usable candidates. The cover
		// endpoint already falls back server-side, but an image can still fail to
		// decode in the browser (a truncated response, a decoder quirk); the card
		// must then move on instead of staying a placeholder for the whole page.
		for _, candidate := range ordered {
			if candidate.ID == chosen.ID || len(card.Fallbacks) >= maxCoverCardFallbacks {
				continue
			}
			if status, _ := a.CoverProxy.Status(movieID, candidate.ID); status == "failed" {
				continue
			}
			card.Fallbacks = append(card.Fallbacks,
				coverProxyPath(movieID, candidate.ID, snapshot.State.Version, true))
		}
		cards[movieID] = card
	}
	return cards, nil
}

// SelectMovieCover pins one candidate belonging to this movie. The image must
// come back as a validated image before the choice is saved: a broken or
// non-image candidate leaves the previous selection and version untouched.
func (a *App) SelectMovieCover(ctx context.Context, movieID, candidateID string, expectedVersion *int64) (*CoverSelectionView, error) {
	snapshot, err := a.Store.MovieCoverSnapshot(ctx, movieID)
	if err != nil {
		return nil, err
	}
	candidates := a.coverCandidates(ctx, snapshot, true)
	var chosen *domain.CoverCandidate
	for index := range candidates {
		if candidates[index].ID == candidateID {
			chosen = &candidates[index]
			break
		}
	}
	if chosen == nil {
		return nil, store.ErrNotFound
	}
	checkCtx, cancel := context.WithTimeout(ctx, coverRequestBudget)
	defer cancel()
	media, err := a.fetchCoverCandidate(checkCtx, snapshot.MovieID, *chosen, false)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCoverCandidateUnusable, err)
	}
	// The proxy validates the container while caching; manual confirmation is
	// stricter and may decode a bounded image end to end. Otherwise a response
	// with a plausible dimension header but a cut-off body could be saved as the
	// operator's choice.
	if _, _, _, err := cover.ValidateCoverData(media.Data); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCoverCandidateUnusable, err)
	}
	if _, err := a.Store.RegisterMovieCoverCandidate(ctx, snapshot.MovieID, *chosen); err != nil {
		return nil, err
	}
	if _, err := a.Store.SetMovieCoverManualIfVersion(ctx, snapshot.MovieID, chosen.ID, expectedVersion); err != nil {
		return nil, err
	}
	return a.MovieCoverCandidates(ctx, snapshot.MovieID)
}

// RestoreAutomaticCover clears the manual pin and returns to precedence order.
func (a *App) RestoreAutomaticCover(ctx context.Context, movieID string, expectedVersion *int64) (*CoverSelectionView, error) {
	if _, err := a.Store.MovieCoverSnapshot(ctx, movieID); err != nil {
		return nil, err
	}
	if _, err := a.Store.ClearMovieCoverManualIfVersion(ctx, movieID, expectedVersion); err != nil {
		return nil, err
	}
	return a.MovieCoverCandidates(ctx, movieID)
}

// ServeMovieCover resolves one candidate and returns validated image bytes.
// The client never supplies a URL, only a candidate id. A named candidate is
// exact unless allowFallback is set: the candidate panel uses the exact form for
// previews and must never see another candidate's bytes, while list cards opt
// into the bounded, precedence-ordered fallback so a cold or failing first
// choice still paints the poster. Candidates already recorded as failed are
// skipped until the failure TTL expires, so a pile of dead historical URLs
// cannot consume the attempt budget and hide a working image.
func (a *App) ServeMovieCover(ctx context.Context, movieID, candidateID string, allowFallback bool) (*CoverMedia, error) {
	ctx, cancel := context.WithTimeout(ctx, coverRequestBudget)
	defer cancel()
	candidateID = strings.TrimSpace(candidateID)
	var snapshot *store.CoverSnapshot
	var lastErr error
	attempts := 0
	triedExplicit := ""
	if candidateID != "" {
		candidate, err := a.Store.MovieCoverCandidate(ctx, movieID, candidateID)
		switch {
		case err == nil:
			// A candidate recorded by an older version can still carry an alias or
			// the import pipeline name; resolve it before request headers are
			// chosen, exactly as the read-only snapshot does for the panel.
			candidate.Source = covermeta.NormalizeSource(candidate.Source)
			if candidate.Source == "momo" || candidate.Source == "import" {
				if snap, snapErr := a.Store.MovieCoverSnapshot(ctx, movieID); snapErr == nil {
					candidate.Source = covermeta.ResolveImageSource(candidate.Source,
						metadataValueString(snap.Metadata, "import", "source_site"),
						metadataValueString(snap.Metadata, "import_source_site"))
				}
			}
			attempts++
			if media, fetchErr := a.fetchCoverCandidate(ctx, movieID, *candidate, false); fetchErr == nil {
				return media, nil
			} else if !allowFallback {
				// An exact preview reports this failure; serving another image here
				// would make the panel attribute it to the candidate that failed.
				return nil, fetchErr
			} else {
				lastErr = fetchErr
			}
			triedExplicit = candidate.ID
			if snap, snapErr := a.Store.MovieCoverSnapshot(ctx, movieID); snapErr != nil {
				return nil, snapErr
			} else {
				snapshot = snap
			}
		case errors.Is(err, store.ErrNotFound):
			// The candidate may be the traceable legacy or screenshot URL that the
			// panel showed before anything was persisted. Resolving it in memory
			// keeps preview read-only; confirmation is what stores it.
			if snap, snapErr := a.Store.MovieCoverSnapshot(ctx, movieID); snapErr != nil {
				return nil, snapErr
			} else {
				snapshot = snap
			}
			transient := a.coverCandidates(ctx, snapshot, true)
			found := false
			for index := range transient {
				if transient[index].ID != candidateID {
					continue
				}
				found = true
				attempts++
				if media, fetchErr := a.fetchCoverCandidate(ctx, movieID, transient[index], false); fetchErr == nil {
					return media, nil
				} else if !allowFallback {
					return nil, fetchErr
				} else {
					lastErr = fetchErr
				}
				triedExplicit = transient[index].ID
				break
			}
			if !found {
				return nil, store.ErrNotFound
			}
		default:
			return nil, err
		}
	}
	if candidateID != "" && !allowFallback {
		// The exact candidate was resolved above and every failure returned; this
		// keeps the no-fallback contract explicit if that changes.
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, ErrCoverUnavailable
	}
	if snapshot == nil {
		var err error
		if snapshot, err = a.Store.MovieCoverSnapshot(ctx, movieID); err != nil {
			return nil, err
		}
	}
	candidates := a.coverCandidates(ctx, snapshot, false)
	ordered := a.orderCoverCandidates(snapshot, candidates)
	if len(ordered) == 0 {
		// Every candidate is manual-only and none has been chosen explicitly.
		if media, ok := a.localCoverMedia(snapshot.MovieID, snapshot.CoverURL); ok {
			return media, nil
		}
		return nil, ErrCoverUnavailable
	}
	selectedID := ordered[0].ID
	for index := range ordered {
		if attempts >= maxCoverAttempts || ctx.Err() != nil {
			break
		}
		candidate := ordered[index]
		if candidate.ID == triedExplicit {
			continue
		}
		// A recent failure is a fact, not a hint: retrying it inside the same
		// request would spend the budget on an image the proxy just rejected.
		// Status becomes unknown again when the TTL expires, which is how a
		// recovered source is picked up without restarting anything.
		if status, _ := a.CoverProxy.Status(snapshot.MovieID, candidate.ID); status == "failed" {
			continue
		}
		attempts++
		media, fetchErr := a.fetchCoverCandidate(ctx, snapshot.MovieID, candidate, candidate.ID != selectedID)
		if fetchErr == nil {
			return media, nil
		}
		lastErr = fetchErr
	}
	if media, ok := a.localCoverMedia(snapshot.MovieID, snapshot.CoverURL); ok {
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

// metadataValueString reads one nested string from decoded JSON metadata.
func metadataValueString(metadata map[string]any, path ...string) string {
	var current any = metadata
	for _, key := range path {
		object, ok := current.(map[string]any)
		if !ok {
			return ""
		}
		current = object[key]
	}
	text, _ := current.(string)
	return text
}

// coverRefererForURL returns the page origin recorded on a provider result. It
// is the best available Referer when a candidate is registered independently of
// the movie row (for example a JavDB detail cover that lost the fill-only merge
// because the primary cover was already set).
func coverRefererForURL(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host + "/"
}

func coverProxyPath(movieID, candidateID string, version int64, allowFallback bool) string {
	path := "/api/movies/" + url.PathEscape(movieID) + "/cover"
	query := url.Values{}
	if strings.TrimSpace(candidateID) != "" {
		query.Set("candidate", candidateID)
	}
	if version > 0 {
		query.Set("v", strconvFormatInt(version))
	}
	if allowFallback {
		query.Set("fallback", "1")
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	return path
}

func strconvFormatInt(value int64) string {
	return strconv.FormatInt(value, 10)
}

// orderCoverCandidates returns manual selection first, then already cached
// candidates before uncached ones, and finally automatic source precedence.
// This lets a crawler/import image that is already on disk paint immediately
// instead of waiting for a live AVFan request. Manual-only screenshot
// candidates are never selected automatically, JavDB candidates are ignored
// while the integration is disabled, and a candidate known to have failed is
// tried last so a stale historical URL cannot push a working image out.
func (a *App) orderCoverCandidates(snapshot *store.CoverSnapshot, candidates []domain.CoverCandidate) []domain.CoverCandidate {
	if snapshot == nil {
		return nil
	}
	javdbEnabled := true
	if a != nil {
		javdbEnabled = a.effectiveJavDBSettings().JavDBEnabled
	}
	type ranked struct {
		candidate domain.CoverCandidate
		status    string
	}
	items := make([]ranked, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.ManualOnly && candidate.ID != snapshot.State.ManualCandidateID {
			continue
		}
		if !javdbEnabled && candidate.ID != snapshot.State.ManualCandidateID &&
			covermeta.NormalizeSource(candidate.Source) == "javdb" {
			continue
		}
		status := "unknown"
		if a != nil && a.CoverProxy != nil {
			status, _ = a.CoverProxy.Status(snapshot.MovieID, candidate.ID)
		}
		items = append(items, ranked{candidate: candidate, status: status})
	}
	statusRank := func(status string) int {
		switch status {
		case "ready":
			return 0
		case "unknown":
			return 1
		case "failed":
			return 3
		default:
			return 2
		}
	}
	tierOf := func(candidate domain.CoverCandidate) int {
		tier := cover.SourceTier(candidate.Source)
		// A movie that predates the candidate table has no recorded origin for
		// the cover it already displays; SourceTier would put it at the untraceable
		// floor and the first low-priority import would take the display away.
		// The stored value is still the current cover, so give it imported-cover
		// precedence while leaving AVFan and JavDB ahead of it.
		if tier < cover.SourceTier("import") && candidate.URL == snapshot.CoverURL {
			tier = cover.SourceTier("import")
		}
		return tier
	}
	sort.SliceStable(items, func(i, j int) bool {
		left, right := items[i], items[j]
		if left.candidate.ID == snapshot.State.ManualCandidateID &&
			right.candidate.ID != snapshot.State.ManualCandidateID {
			return true
		}
		if right.candidate.ID == snapshot.State.ManualCandidateID {
			return false
		}
		if leftRank, rightRank := statusRank(left.status), statusRank(right.status); leftRank != rightRank {
			return leftRank < rightRank
		}
		leftTier, rightTier := tierOf(left.candidate), tierOf(right.candidate)
		if leftTier != rightTier {
			return leftTier > rightTier
		}
		leftCurrent := left.candidate.URL == snapshot.CoverURL
		rightCurrent := right.candidate.URL == snapshot.CoverURL
		if leftCurrent != rightCurrent {
			return leftCurrent
		}
		return left.candidate.CreatedAt.After(right.candidate.CreatedAt)
	})
	out := make([]domain.CoverCandidate, 0, len(items))
	for _, item := range items {
		out = append(out, item.candidate)
	}
	return out
}

func (a *App) localCoverMedia(movieID, coverURL string) (*CoverMedia, bool) {
	raw := strings.TrimSpace(coverURL)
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

// coverRequestHeaders sends a page referer and only same-site credentials. A
// cookie is attached only when both the configured origin and the image URL
// are explicitly HTTPS: a plaintext image must not receive a session cookie,
// and an unconfigured source never does.
func (a *App) coverRequestHeaders(source, referer, rawURL string) map[string]string {
	settings := a.Integrations.Settings()
	baseURL := strings.TrimSpace(referer)
	cookie := ""
	switch covermeta.NormalizeSource(source) {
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
	case "agaghhh":
		// x1080/AGAGHHH is its own image site. Using the Sehuatang base URL put
		// the wrong Referer on every request; the configured source is the
		// authoritative page origin. There is no AGAGHHH cookie setting.
		if configured := sourceBaseURL(a.Config, "agaghhh"); configured != "" {
			baseURL = strings.TrimRight(configured, "/") + "/"
		}
	case "x1080":
		// A legacy alias may still arrive as x1080; prefer a source configured
		// under that exact id, then the AGAGHHH source it belongs to. It must
		// never inherit Sehuatang's Referer or cookie.
		configured := sourceBaseURL(a.Config, "x1080")
		if configured == "" {
			configured = sourceBaseURL(a.Config, "agaghhh")
		}
		if configured != "" {
			baseURL = strings.TrimRight(configured, "/") + "/"
		}
	}
	headers := map[string]string{}
	if strings.TrimSpace(baseURL) != "" {
		headers["Referer"] = baseURL
	}
	if strings.TrimSpace(cookie) != "" && sameOriginHost(rawURL, baseURL) && httpsOrigin(rawURL) && httpsOrigin(baseURL) {
		headers["Cookie"] = cookie
	}
	return headers
}

func httpsOrigin(rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	return err == nil && strings.EqualFold(parsed.Scheme, "https") && parsed.Hostname() != ""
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
// Unlike the read-only views, an explicit repair may persist the legacy cover
// so the movie keeps a usable candidate after the upgrade.
func (a *App) repairCoverCandidates(ctx context.Context, movie *domain.Movie, javdbBudget *int) (*CoverMedia, error) {
	snapshot, err := a.Store.MovieCoverSnapshot(ctx, movie.ID)
	if err != nil {
		return nil, err
	}
	candidates := a.coverCandidates(ctx, snapshot, false)
	for _, candidate := range candidates {
		if candidate.Origin == "legacy" {
			if _, err := a.Store.RegisterMovieCoverCandidate(ctx, movie.ID, candidate); err != nil {
				return nil, err
			}
		}
	}
	if len(candidates) > len(snapshot.Candidates) {
		if refreshed, err := a.Store.MovieCoverSnapshot(ctx, movie.ID); err == nil {
			snapshot = refreshed
			candidates = a.coverCandidates(ctx, snapshot, false)
		}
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
			candidate, provider, jErr := a.javdbCandidate(ctx, movie, movie.ID)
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
				if refreshed, err := a.Store.MovieCoverSnapshot(ctx, movie.ID); err == nil {
					snapshot = refreshed
					candidates = a.coverCandidates(ctx, snapshot, false)
				}
			}
		}
	}
	if len(candidates) == 0 {
		return nil, ErrCoverUnavailable
	}
	ordered := a.orderCoverCandidates(snapshot, candidates)
	var lastErr error
	for index := range ordered {
		if index >= maxCoverAttempts || ctx.Err() != nil {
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
