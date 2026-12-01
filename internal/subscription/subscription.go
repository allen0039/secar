package subscription

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"mgb-light/internal/domain"
)

const (
	KindAVFanRanking = "avfan_ranking"
	KindAVFanSearch  = "avfan_search"
	KindJavDBSearch  = "javdb_search"
	// KindJavDBAPISearch uses the mobile App API (jdSignature + JSON).
	KindJavDBAPISearch = "javdb_api_search"
	KindSeHuaTang      = "sehuatang_sync"

	StateNew      = "new"
	StateBackfill = "backfill"
	StateWatch    = "watch"
	StatePaused   = "paused"

	ModeWatch    = "watch"
	ModeBackfill = "backfill"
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

func (s *Subscription) Normalize() {
	s.Name = strings.TrimSpace(s.Name)
	s.Kind = strings.ToLower(strings.TrimSpace(s.Kind))
	s.SourceID = strings.TrimSpace(s.SourceID)
	s.Query = strings.TrimSpace(s.Query)
	s.InitialMode = strings.ToLower(strings.TrimSpace(s.InitialMode))
	s.State = strings.ToLower(strings.TrimSpace(s.State))
	if s.Kind == "" {
		s.Kind = KindAVFanRanking
	}
	if s.SourceID == "" {
		switch s.Kind {
		case KindJavDBSearch:
			s.SourceID = "javdb"
		case KindJavDBAPISearch:
			s.SourceID = "javdbapi"
		case KindSeHuaTang:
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
}

func (s Subscription) Validate() error {
	s.Normalize()
	if s.ID == "" || s.Name == "" {
		return errors.New("subscription id and name are required")
	}
	switch s.Kind {
	case KindAVFanRanking, KindAVFanSearch, KindJavDBSearch, KindJavDBAPISearch, KindSeHuaTang:
	default:
		return errors.New("subscription kind must be avfan_ranking, avfan_search, javdb_search, javdb_api_search, or sehuatang_sync")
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
	if s.Kind == KindAVFanSearch && s.Query == "" {
		return errors.New("AVFan search subscription requires query")
	}
	if s.Kind == KindJavDBSearch && s.Query == "" {
		return errors.New("JavDB search subscription requires query")
	}
	if s.Kind == KindJavDBAPISearch && s.Query == "" {
		return errors.New("JavDB App API search subscription requires query")
	}
	if err := s.Conditions.Validate(); err != nil {
		return err
	}
	return nil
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
