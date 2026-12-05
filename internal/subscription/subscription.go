package subscription

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"mgb-light/internal/domain"
	"mgb-light/internal/match"
	"mgb-light/internal/quality"
)

const (
	KindAVFanRanking = "avfan_ranking"
	KindAVFanSearch  = "avfan_search"
	KindJavDBSearch  = "javdb_search"
	// KindJavDBAPISearch uses the mobile App API (jdSignature + JSON).
	KindJavDBAPISearch = "javdb_api_search"
	KindSeHuaTang      = "sehuatang_sync"

	// Phase 2 unified subscription kinds.
	KindMovie    = "movie"     // A: track one production code.
	KindActor    = "actor"     // B: track an actress.
	KindMaker    = "maker"     // B: track a studio/maker.
	KindSeries   = "series"    // B: track a series.
	KindPoolRule = "pool_rule" // C: watch every resource that enters the pool.

	StateNew      = "new"
	StateBackfill = "backfill"
	StateWatch    = "watch"
	StatePaused   = "paused"

	ModeWatch    = "watch"
	ModeBackfill = "backfill"

	// Delivery targets accepted by a subscription.
	DeliveryAuto      = "auto"
	DeliveryCD2       = "cd2"
	DeliveryQB        = "qbittorrent"
	DeliveryPushRules = "push_rules"

	// subscription_items lifecycle states.
	ItemWaitingResource = "waiting_resource"
	ItemWaitingDelay    = "waiting_delay"
	ItemPendingReview   = "pending_review"
	ItemPushed          = "pushed"
	ItemUpgrading       = "upgrading"
	ItemPendingCleanup  = "pending_cleanup"
	ItemCompleted       = "completed"
	ItemSkippedEmby     = "skipped_emby"
	ItemUserDeleted     = "user_deleted"
	ItemIgnored         = "ignored"
	ItemBaseline        = "baseline"
)

type Conditions struct {
	Codes        []string `json:"codes,omitempty"`
	CodePrefixes []string `json:"code_prefixes,omitempty"`
	Actors       []string `json:"actors,omitempty"`
	Makers       []string `json:"makers,omitempty"`
	Series       []string `json:"series,omitempty"`
	Tags         []string `json:"tags,omitempty"`
	TitleRegex   string   `json:"title_regex,omitempty"`
	MinRating    float64  `json:"min_rating,omitempty"`
	Uncensored   *bool    `json:"uncensored,omitempty"`
}

// ItemCounts is the per-subscription counter snapshot the console renders as
// state pills. It is derived from subscription_items, never cached in a row.
type ItemCounts struct {
	Total           int `json:"total"`
	WaitingResource int `json:"waiting_resource"`
	WaitingDelay    int `json:"waiting_delay"`
	PendingReview   int `json:"pending_review"`
	Pushed          int `json:"pushed"`
	Upgrading       int `json:"upgrading"`
	PendingCleanup  int `json:"pending_cleanup"`
	Completed       int `json:"completed"`
	SkippedEmby     int `json:"skipped_emby"`
	UserDeleted     int `json:"user_deleted"`
	Ignored         int `json:"ignored"`
}

// Item is one tracked movie inside a subscription. Movie/Resource and the
// label fields are read-only enrichment filled by the store for the console.
type Item struct {
	SubscriptionID string         `json:"subscription_id"`
	ItemKey        string         `json:"item_key"`
	MovieID        string         `json:"movie_id,omitempty"`
	ResourceID     string         `json:"resource_id,omitempty"`
	State          string         `json:"state"`
	Code           string         `json:"code,omitempty"`
	DeliveryJobID  string         `json:"delivery_job_id,omitempty"`
	CurrentTier    int            `json:"current_tier"`
	DesiredTier    int            `json:"desired_tier"`
	EligibleAt     *time.Time     `json:"eligible_at,omitempty"`
	EmbyItemIDs    []string       `json:"emby_item_ids,omitempty"`
	FirstSeenAt    time.Time      `json:"first_seen_at,omitempty"`
	LastSeenAt     time.Time      `json:"last_seen_at,omitempty"`
	UpdatedAt      time.Time      `json:"updated_at,omitempty"`
	Metadata       map[string]any `json:"metadata,omitempty"`

	Movie            *domain.Movie    `json:"movie,omitempty"`
	Resource         *domain.Resource `json:"resource,omitempty"`
	CurrentTierLabel string           `json:"current_tier_label,omitempty"`
	DesiredTierLabel string           `json:"desired_tier_label,omitempty"`
}

type Subscription struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Enabled         bool           `json:"enabled"`
	Kind            string         `json:"kind"`
	SourceID        string         `json:"source_id"`
	Query           string         `json:"query"`
	Conditions      Conditions     `json:"conditions"`
	IntervalMinutes int            `json:"interval_minutes"`
	InitialMode     string         `json:"initial_mode"`
	MaxPages        int            `json:"max_pages"`
	AutoPush        bool           `json:"auto_push"`
	Notify          bool           `json:"notify_telegram"`
	State           string         `json:"state"`
	Cursor          map[string]any `json:"cursor,omitempty"`
	LastRunAt       *time.Time     `json:"last_run_at,omitempty"`
	NextRunAt       time.Time      `json:"next_run_at"`
	CreatedAt       time.Time      `json:"created_at,omitempty"`
	UpdatedAt       time.Time      `json:"updated_at,omitempty"`

	TargetType         string      `json:"target_type,omitempty"`
	TargetValue        string      `json:"target_value,omitempty"`
	DeliveryTarget     string      `json:"delivery_target,omitempty"`
	SavePath           string      `json:"save_path,omitempty"`
	SkipEmbyExisting   bool        `json:"skip_emby_existing"`
	IncludeKeywords    []string    `json:"include_keywords,omitempty"`
	ExcludeKeywords    []string    `json:"exclude_keywords,omitempty"`
	Forums             []string    `json:"forums,omitempty"`
	Sources            []string    `json:"sources,omitempty"`
	MinSizeBytes       int64       `json:"min_size_bytes,omitempty"`
	MaxSizeBytes       int64       `json:"max_size_bytes,omitempty"`
	RequiredTier       int         `json:"required_tier,omitempty"`
	UpgradeEnabled     bool        `json:"upgrade_enabled,omitempty"`
	UpgradeCutoffTier  int         `json:"upgrade_cutoff_tier,omitempty"`
	UpgradeCleanupMode string      `json:"upgrade_cleanup_mode,omitempty"`
	DelayHours         int         `json:"delay_hours,omitempty"`
	Counts             *ItemCounts `json:"counts,omitempty"`
}

type Run struct {
	ID             string     `json:"id"`
	SubscriptionID string     `json:"subscription_id"`
	Status         string     `json:"status"`
	Scanned        int        `json:"scanned"`
	Matched        int        `json:"matched"`
	NewItems       int        `json:"new_items"`
	Pushed         int        `json:"pushed"`
	Error          string     `json:"error,omitempty"`
	StartedAt      time.Time  `json:"started_at"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
}

var deliveryTargets = map[string]bool{
	DeliveryAuto: true, DeliveryCD2: true, DeliveryQB: true, DeliveryPushRules: true,
}

func (s *Subscription) Normalize() {
	s.Name = strings.TrimSpace(s.Name)
	s.Kind = strings.ToLower(strings.TrimSpace(s.Kind))
	s.SourceID = strings.TrimSpace(s.SourceID)
	s.Query = strings.TrimSpace(s.Query)
	s.InitialMode = strings.ToLower(strings.TrimSpace(s.InitialMode))
	s.State = strings.ToLower(strings.TrimSpace(s.State))
	s.TargetType = strings.ToLower(strings.TrimSpace(s.TargetType))
	s.TargetValue = strings.TrimSpace(s.TargetValue)
	s.SavePath = strings.TrimSpace(s.SavePath)
	s.UpgradeCleanupMode = strings.ToLower(strings.TrimSpace(s.UpgradeCleanupMode))
	s.DeliveryTarget = normalizeDeliveryTarget(s.DeliveryTarget)
	s.IncludeKeywords = normalizeStringList(s.IncludeKeywords)
	s.ExcludeKeywords = normalizeStringList(s.ExcludeKeywords)
	s.Forums = normalizeStringList(s.Forums)
	s.Sources = normalizeStringList(s.Sources)
	if s.Kind == "" {
		s.Kind = KindAVFanRanking
	}
	if s.Kind == KindMovie {
		s.TargetType = "movie"
		s.TargetValue = match.NormalizeCode(s.TargetValue)
		if s.TargetValue == "" && len(s.Conditions.Codes) > 0 {
			s.TargetValue = match.NormalizeCode(s.Conditions.Codes[0])
		}
		if s.TargetValue != "" {
			s.Conditions.Codes = normalizeCodes(append([]string{s.TargetValue}, s.Conditions.Codes...))
		}
	} else if s.Kind == KindActor || s.Kind == KindMaker || s.Kind == KindSeries {
		s.TargetType = s.Kind
	} else if s.Kind == KindPoolRule {
		s.TargetType = "pool_rule"
	} else if s.TargetType == "" {
		s.TargetType = "source"
	}
	if s.SourceID == "" {
		switch s.Kind {
		case KindJavDBSearch:
			s.SourceID = "javdb"
		case KindJavDBAPISearch:
			s.SourceID = "javdbapi"
		case KindSeHuaTang, KindPoolRule:
			s.SourceID = "sehuatang"
		default:
			s.SourceID = "avfan"
		}
	}
	if s.IntervalMinutes < 5 {
		s.IntervalMinutes = 60
	}
	if s.IntervalMinutes > 10080 {
		s.IntervalMinutes = 10080
	}
	if s.InitialMode == "" {
		s.InitialMode = ModeWatch
	}
	if s.MaxPages <= 0 {
		s.MaxPages = 1
	}
	if s.MaxPages > 10 {
		s.MaxPages = 10
	}
	if s.State == "" {
		if s.InitialMode == ModeBackfill {
			s.State = StateBackfill
		} else {
			s.State = StateNew
		}
	}
	if s.NextRunAt.IsZero() {
		s.NextRunAt = time.Now().UTC()
	}
	if s.Cursor == nil {
		s.Cursor = map[string]any{}
	}
	if s.UpgradeCutoffTier == 0 {
		s.UpgradeCutoffTier = 4
	}
	if s.UpgradeCleanupMode == "" {
		s.UpgradeCleanupMode = "confirm"
	}
}

func normalizeDeliveryTarget(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", DeliveryAuto, "automatic":
		return DeliveryAuto
	case DeliveryCD2, "clouddrive2":
		return DeliveryCD2
	case DeliveryQB, "qb", "qbittorrent":
		return DeliveryQB
	case DeliveryPushRules, "push", "rules":
		return DeliveryPushRules
	default:
		return strings.ToLower(strings.TrimSpace(value))
	}
}

func normalizeStringList(values []string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		key := strings.ToLower(value)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, value)
	}
	return out
}

func normalizeCodes(values []string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		code := match.NormalizeCode(value)
		if code == "" || seen[code] {
			continue
		}
		seen[code] = true
		out = append(out, code)
	}
	return out
}

func (s Subscription) Validate() error {
	s.Normalize()
	if s.ID == "" || s.Name == "" {
		return errors.New("subscription id and name are required")
	}
	switch s.Kind {
	case KindAVFanRanking, KindAVFanSearch, KindJavDBSearch, KindJavDBAPISearch, KindSeHuaTang,
		KindMovie, KindActor, KindMaker, KindSeries, KindPoolRule:
	default:
		return errors.New("subscription kind is not supported")
	}
	switch s.InitialMode {
	case ModeWatch, ModeBackfill:
	default:
		return errors.New("subscription initial_mode must be watch or backfill")
	}
	switch s.State {
	case StateNew, StateBackfill, StateWatch, StatePaused:
	default:
		return errors.New("subscription state is invalid")
	}
	if !deliveryTargets[s.DeliveryTarget] {
		return errors.New("subscription delivery_target must be auto, cd2, qbittorrent, or push_rules")
	}
	if s.RequiredTier < 0 || s.RequiredTier > 4 {
		return errors.New("subscription required_tier must be between 0 and 4")
	}
	if s.UpgradeCutoffTier < 1 || s.UpgradeCutoffTier > 4 {
		return errors.New("subscription upgrade_cutoff_tier must be between 1 and 4")
	}
	switch s.UpgradeCleanupMode {
	case "confirm", "auto", "keep":
	default:
		return errors.New("subscription upgrade_cleanup_mode must be confirm, auto, or keep")
	}
	if s.DelayHours < 0 || s.DelayHours > 168 {
		return errors.New("subscription delay_hours must be between 0 and 168")
	}
	if s.MinSizeBytes < 0 || s.MaxSizeBytes < 0 {
		return errors.New("subscription size limits must not be negative")
	}
	if s.MaxSizeBytes > 0 && s.MinSizeBytes > s.MaxSizeBytes {
		return errors.New("subscription min_size_bytes must not exceed max_size_bytes")
	}
	if len(s.IncludeKeywords) > 200 || len(s.ExcludeKeywords) > 200 {
		return errors.New("subscription keyword list is too long")
	}
	switch s.Kind {
	case KindMovie:
		if s.TargetValue == "" && len(normalizeCodes(s.Conditions.Codes)) == 0 {
			return errors.New("movie subscription requires target_value or conditions.codes")
		}
	case KindActor:
		if s.TargetValue == "" && len(s.Conditions.Actors) == 0 {
			return errors.New("actor subscription requires a target actor")
		}
	case KindMaker:
		if s.TargetValue == "" && len(s.Conditions.Makers) == 0 {
			return errors.New("maker subscription requires a target maker")
		}
	case KindSeries:
		if s.TargetValue == "" && len(s.Conditions.Series) == 0 {
			return errors.New("series subscription requires a target series")
		}
	case KindPoolRule:
		if !s.hasPoolFilter() {
			return errors.New("pool rule subscription requires at least one filter condition")
		}
	case KindAVFanSearch:
		if s.Query == "" {
			return errors.New("AVFan search subscription requires query")
		}
	case KindJavDBSearch:
		if s.Query == "" {
			return errors.New("JavDB search subscription requires query")
		}
	case KindJavDBAPISearch:
		if s.Query == "" {
			return errors.New("JavDB App API search subscription requires query")
		}
	}
	if err := s.Conditions.Validate(); err != nil {
		return err
	}
	return nil
}

func (s Subscription) hasPoolFilter() bool {
	if len(s.Sources) > 0 || len(s.Forums) > 0 || len(s.IncludeKeywords) > 0 ||
		s.RequiredTier > 0 || s.MinSizeBytes > 0 || s.MaxSizeBytes > 0 {
		return true
	}
	return !s.Conditions.Empty()
}

func (c Conditions) Empty() bool {
	return len(c.Codes) == 0 && len(c.CodePrefixes) == 0 && len(c.Actors) == 0 &&
		len(c.Makers) == 0 && len(c.Series) == 0 && len(c.Tags) == 0 &&
		strings.TrimSpace(c.TitleRegex) == "" && c.MinRating == 0 && c.Uncensored == nil
}

func (c Conditions) Validate() error {
	if len(c.TitleRegex) > 512 {
		return errors.New("subscription title_regex is too long")
	}
	if c.TitleRegex != "" {
		if _, err := regexp.Compile("(?i)" + c.TitleRegex); err != nil {
			return fmt.Errorf("invalid subscription title_regex: %w", err)
		}
	}
	if c.MinRating < 0 || c.MinRating > 10 {
		return errors.New("subscription min_rating must be between 0 and 10")
	}
	for _, values := range [][]string{c.Codes, c.CodePrefixes, c.Actors, c.Makers, c.Series, c.Tags} {
		if len(values) > 200 {
			return errors.New("subscription condition list is too long")
		}
	}
	return nil
}

func (c Conditions) Match(movie domain.Movie) bool {
	code := strings.ToUpper(strings.TrimSpace(movie.NormalizedCode))
	if len(c.Codes) > 0 && !containsFold(c.Codes, code) {
		return false
	}
	if len(c.CodePrefixes) > 0 {
		matched := false
		for _, prefix := range c.CodePrefixes {
			prefix = strings.ToUpper(strings.TrimSpace(prefix))
			if prefix != "" && strings.HasPrefix(code, prefix) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if len(c.Actors) > 0 && !performersMatch(movie.Performers, c.Actors) {
		return false
	}
	if len(c.Makers) > 0 && !containsFold(c.Makers, movie.Maker) {
		return false
	}
	if len(c.Series) > 0 && !containsFold(c.Series, movie.Series) {
		return false
	}
	if len(c.Tags) > 0 && !anyContainsFold(movie.Tags, c.Tags) {
		return false
	}
	if c.MinRating > 0 && movie.Rating < c.MinRating {
		return false
	}
	if c.Uncensored != nil {
		value, ok := boolMetadata(movie.Metadata, "import", "uncensored")
		if !ok || value != *c.Uncensored {
			return false
		}
	}
	if c.TitleRegex != "" {
		pattern := regexp.MustCompile("(?i)" + c.TitleRegex)
		if !pattern.MatchString(movie.Title + " " + movie.NormalizedCode) {
			return false
		}
	}
	return true
}

// MatchMovie reports whether a movie belongs to this subscription. It handles
// the A/B entity kinds in addition to the shared condition filter.
func (s Subscription) MatchMovie(movie domain.Movie) (bool, []string) {
	reasons := []string{}
	switch s.Kind {
	case KindMovie:
		target := match.NormalizeCode(s.TargetValue)
		if target == "" && len(s.Conditions.Codes) > 0 {
			target = match.NormalizeCode(s.Conditions.Codes[0])
		}
		if target != "" && !strings.EqualFold(match.NormalizeCode(movie.NormalizedCode), target) {
			return false, nil
		}
		if target != "" {
			reasons = append(reasons, "番号匹配 "+target)
		}
	case KindActor:
		target := s.TargetValue
		if target == "" && len(s.Conditions.Actors) > 0 {
			target = s.Conditions.Actors[0]
		}
		if target != "" {
			if !performersMatch(movie.Performers, []string{target}) {
				return false, nil
			}
			reasons = append(reasons, "演员匹配 "+target)
		}
	case KindMaker:
		target := s.TargetValue
		if target == "" && len(s.Conditions.Makers) > 0 {
			target = s.Conditions.Makers[0]
		}
		if target != "" {
			if !strings.EqualFold(strings.TrimSpace(movie.Maker), target) {
				return false, nil
			}
			reasons = append(reasons, "片商匹配 "+target)
		}
	case KindSeries:
		target := s.TargetValue
		if target == "" && len(s.Conditions.Series) > 0 {
			target = s.Conditions.Series[0]
		}
		if target != "" {
			if !strings.EqualFold(strings.TrimSpace(movie.Series), target) {
				return false, nil
			}
			reasons = append(reasons, "系列匹配 "+target)
		}
	case KindPoolRule:
		// Pool rules are driven purely by their filter set.
	default:
		// Legacy discovery kinds rely on their condition filter only.
	}
	if !s.Conditions.Match(movie) {
		return false, nil
	}
	return true, reasons
}

// MatchResource applies C-style filters and delivery compatibility to one
// resource of a matched movie.
func (s Subscription) MatchResource(movie domain.Movie, resource domain.Resource) (bool, []string) {
	reasons := []string{}
	if metadataString(resource.Metadata, "kind") == "collection" ||
		importMetadataString(resource.Metadata, "kind") == "collection" {
		return false, []string{"合集资源不参与订阅"}
	}
	if len(s.Sources) > 0 && !containsFold(s.Sources, resource.SourceID) {
		return false, nil
	}
	if len(s.Sources) > 0 {
		reasons = append(reasons, "来源 "+resource.SourceID)
	}
	if len(s.Forums) > 0 {
		matched := false
		for _, key := range []string{"forum_id", "forum_type", "forum_name"} {
			value := importMetadataString(resource.Metadata, key)
			if value != "" && containsFold(s.Forums, value) {
				matched = true
				break
			}
		}
		if !matched {
			return false, nil
		}
		reasons = append(reasons, "板块匹配")
	}
	if s.MinSizeBytes > 0 && resource.SizeBytes > 0 && resource.SizeBytes < s.MinSizeBytes {
		return false, nil
	}
	if s.MaxSizeBytes > 0 && resource.SizeBytes > s.MaxSizeBytes {
		return false, nil
	}
	text := strings.Join([]string{
		movie.NormalizedCode, movie.Title, resource.Name, resource.BodyText, resource.Attachment,
	}, "\n")
	if len(s.IncludeKeywords) > 0 {
		matched := false
		for _, keyword := range s.IncludeKeywords {
			if strings.Contains(strings.ToLower(text), strings.ToLower(keyword)) {
				matched = true
				break
			}
		}
		if !matched {
			return false, nil
		}
		reasons = append(reasons, "包含关键词")
	}
	for _, keyword := range s.ExcludeKeywords {
		if strings.Contains(strings.ToLower(text), strings.ToLower(keyword)) {
			return false, []string{"命中排除词：" + keyword}
		}
	}
	profile := quality.ClassifyResource(movie, resource)
	if s.RequiredTier > 0 && int(profile.Tier) < s.RequiredTier {
		return false, nil
	}
	if s.RequiredTier > 0 {
		reasons = append(reasons, "版本≥"+quality.TierLabel(quality.Tier(s.RequiredTier)))
	}
	asset := strings.ToLower(strings.TrimSpace(resource.AssetType))
	switch asset {
	case "magnet", "torrent_file", "ed2k":
	default:
		return false, []string{"不可投递资源：" + asset}
	}
	switch s.DeliveryTarget {
	case DeliveryQB:
		if asset == "ed2k" {
			return false, nil
		}
	case DeliveryCD2:
		if asset == "torrent_file" {
			return false, nil
		}
	}
	return true, reasons
}

// PickBestResource selects exactly one resource for a movie so a post with five
// duplicate magnets never submits five downloads.
func PickBestResource(sub Subscription, movie domain.Movie, resources []domain.Resource) (*domain.Resource, quality.Profile, []string) {
	var best *pick
	for index := range resources {
		resource := resources[index]
		ok, reasons := sub.MatchResource(movie, resource)
		if !ok {
			continue
		}
		candidate := match.ScoreCandidate(movie, resource, match.DefaultScoreOptions())
		profile := quality.ClassifyResource(movie, resource)
		current := &pick{resource: resource, profile: profile, candidate: candidate, reasons: reasons}
		if best == nil || pickBetter(*current, *best) {
			best = current
		}
	}
	if best == nil {
		return nil, quality.Profile{}, nil
	}
	resource := best.resource
	reasons := append([]string{}, best.reasons...)
	if best.candidate.Reason != "" {
		reasons = append(reasons, best.candidate.Reason)
	}
	return &resource, best.profile, reasons
}

func pickBetter(a, b pick) bool {
	if a.profile.Tier != b.profile.Tier {
		return a.profile.Tier > b.profile.Tier
	}
	aAuto := a.candidate.Status == domain.MatchAutomatic
	bAuto := b.candidate.Status == domain.MatchAutomatic
	if aAuto != bAuto {
		return aAuto
	}
	if a.candidate.Score != b.candidate.Score {
		return a.candidate.Score > b.candidate.Score
	}
	aRank, aKnown := sizePreference(a.resource.SizeBytes)
	bRank, bKnown := sizePreference(b.resource.SizeBytes)
	if aKnown != bKnown {
		return aKnown
	}
	if aKnown && aRank != bRank {
		return aRank < bRank
	}
	if !a.resource.CreatedAt.Equal(b.resource.CreatedAt) {
		return a.resource.CreatedAt.After(b.resource.CreatedAt)
	}
	return a.resource.ID < b.resource.ID
}

type pick struct {
	resource  domain.Resource
	profile   quality.Profile
	candidate domain.Candidate
	reasons   []string
}

// sizePreference prefers a known size closest to a comfortable 2 GiB target.
func sizePreference(size int64) (int64, bool) {
	if size <= 0 {
		return 0, false
	}
	const target = int64(2) << 30
	diff := size - target
	if diff < 0 {
		diff = -diff
	}
	return diff, true
}

func metadataString(metadata map[string]any, key string) string {
	if metadata == nil {
		return ""
	}
	return stringValue(metadata[key])
}

func importMetadataString(metadata map[string]any, key string) string {
	if metadata == nil {
		return ""
	}
	raw, ok := metadata["import"]
	if !ok {
		return ""
	}
	switch typed := raw.(type) {
	case map[string]any:
		return stringValue(typed[key])
	case map[string]string:
		return strings.TrimSpace(typed[key])
	}
	return ""
}

func stringValue(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case nil:
		return ""
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", typed))
	}
}

func containsFold(values []string, target string) bool {
	target = strings.TrimSpace(target)
	for _, value := range values {
		if strings.EqualFold(strings.TrimSpace(value), target) {
			return true
		}
	}
	return false
}

func anyContainsFold(haystack, needles []string) bool {
	for _, needle := range needles {
		for _, value := range haystack {
			if strings.Contains(strings.ToLower(value), strings.ToLower(strings.TrimSpace(needle))) {
				return true
			}
		}
	}
	return false
}

func performersMatch(performers []domain.Performer, wanted []string) bool {
	for _, performer := range performers {
		if containsFold(wanted, performer.Name) {
			return true
		}
	}
	return false
}

func boolMetadata(metadata map[string]any, path ...string) (bool, bool) {
	var current any = metadata
	for _, key := range path {
		object, ok := current.(map[string]any)
		if !ok {
			return false, false
		}
		current = object[key]
	}
	value, ok := current.(bool)
	return value, ok
}

// SortItems orders items for a stable console listing.
func SortItems(items []Item) {
	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].LastSeenAt.Equal(items[j].LastSeenAt) {
			return items[i].LastSeenAt.After(items[j].LastSeenAt)
		}
		return items[i].ItemKey < items[j].ItemKey
	})
}
