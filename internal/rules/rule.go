// Package rules evaluates deterministic push policies. It is deliberately
// transport-free: callers decide whether a match is only a preview or an
// actual delivery.
package rules

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"mgb-light/internal/domain"
)

type Conditions struct {
	Codes            []string `json:"codes,omitempty"`
	CodePrefixes     []string `json:"code_prefixes,omitempty"`
	Actors           []string `json:"actors,omitempty"`
	Makers           []string `json:"makers,omitempty"`
	Series           []string `json:"series,omitempty"`
	Tags             []string `json:"tags,omitempty"`
	Sources          []string `json:"sources,omitempty"`
	AssetTypes       []string `json:"asset_types,omitempty"`
	Quality          []string `json:"quality,omitempty"`
	Forums           []string `json:"forums,omitempty"`
	Uncensored       *bool    `json:"uncensored,omitempty"`
	MinSizeBytes     int64    `json:"min_size_bytes,omitempty"`
	MaxSizeBytes     int64    `json:"max_size_bytes,omitempty"`
	TitleRegex       string   `json:"title_regex,omitempty"`
	AllowCollections bool     `json:"allow_collections,omitempty"`
}

type Rule struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Enabled    bool       `json:"enabled"`
	Priority   int        `json:"priority"`
	Conditions Conditions `json:"conditions"`
	Target     string     `json:"target"`
	SavePath   string     `json:"save_path,omitempty"`
	AutoApply  bool       `json:"auto_apply"`
	Notify     bool       `json:"notify_telegram"`
	CreatedAt  time.Time  `json:"created_at,omitempty"`
	UpdatedAt  time.Time  `json:"updated_at,omitempty"`
}

type Decision struct {
	RuleID    string   `json:"rule_id"`
	RuleName  string   `json:"rule_name"`
	Priority  int      `json:"priority"`
	Target    string   `json:"target"`
	SavePath  string   `json:"save_path,omitempty"`
	AutoApply bool     `json:"auto_apply"`
	Notify    bool     `json:"notify_telegram"`
	Matched   bool     `json:"matched"`
	Reasons   []string `json:"reasons,omitempty"`
	Error     string   `json:"error,omitempty"`
}

func (r Rule) Validate() error {
	if strings.TrimSpace(r.ID) == "" {
		return errors.New("rule id is required")
	}
	if strings.TrimSpace(r.Name) == "" {
		return errors.New("rule name is required")
	}
	switch strings.ToLower(strings.TrimSpace(r.Target)) {
	// aria2 is not implemented; accepting it would create rules that always
	// fail at delivery time with "push target is not implemented".
	case "qbittorrent", "clouddrive2", "cd2":
	default:
		return errors.New("rule target must be qbittorrent or cd2/clouddrive2")
	}
	if r.Priority < 0 || r.Priority > 10000 {
		return errors.New("rule priority must be between 0 and 10000")
	}
	if r.Conditions.MinSizeBytes < 0 || r.Conditions.MaxSizeBytes < 0 {
		return errors.New("rule size bounds cannot be negative")
	}
	if r.Conditions.MinSizeBytes > 0 && r.Conditions.MaxSizeBytes > 0 &&
		r.Conditions.MinSizeBytes > r.Conditions.MaxSizeBytes {
		return errors.New("rule min_size_bytes cannot exceed max_size_bytes")
	}
	if len(r.Conditions.TitleRegex) > 512 {
		return errors.New("rule title_regex is too long")
	}
	if r.Conditions.TitleRegex != "" {
		if _, err := compileTitle(r.Conditions.TitleRegex); err != nil {
			return fmt.Errorf("invalid title_regex: %w", err)
		}
	}
	if ruleIsUnbounded(r.Conditions) {
		return errors.New("rule must contain at least one condition; use a code prefix such as \"FC2-PPV-\" for broad rules")
	}
	return nil
}

func (r Rule) Evaluate(movie domain.Movie, resource domain.Resource) Decision {
	decision := Decision{
		RuleID: r.ID, RuleName: r.Name, Priority: r.Priority,
		Target: normalizeTarget(r.Target), SavePath: r.SavePath,
		AutoApply: r.AutoApply, Notify: r.Notify,
	}
	conditions := r.Conditions
	if isCollection(resource) && !conditions.AllowCollections {
		decision.Error = "collection_not_allowed"
		return decision
	}
	add := func(reason string) { decision.Reasons = append(decision.Reasons, reason) }
	code := strings.ToUpper(strings.TrimSpace(movie.NormalizedCode))
	if len(conditions.Codes) > 0 {
		if !containsFold(conditions.Codes, code) {
			decision.Error = "code_mismatch"
			return decision
		}
		add("code")
	}
	if len(conditions.CodePrefixes) > 0 {
		matched := false
		for _, prefix := range conditions.CodePrefixes {
			if prefix = strings.ToUpper(strings.TrimSpace(prefix)); prefix != "" && strings.HasPrefix(code, prefix) {
				matched = true
				break
			}
		}
		if !matched {
			decision.Error = "code_prefix_mismatch"
			return decision
		}
		add("code_prefix")
	}
	if len(conditions.Actors) > 0 && !performerMatches(movie.Performers, conditions.Actors) {
		decision.Error = "actor_mismatch"
		return decision
	} else if len(conditions.Actors) > 0 {
		add("actor")
	}
	if len(conditions.Makers) > 0 && !containsFold(conditions.Makers, movie.Maker) {
		decision.Error = "maker_mismatch"
		return decision
	} else if len(conditions.Makers) > 0 {
		add("maker")
	}
	if len(conditions.Series) > 0 && !containsFold(conditions.Series, movie.Series) {
		decision.Error = "series_mismatch"
		return decision
	} else if len(conditions.Series) > 0 {
		add("series")
	}
	if len(conditions.Tags) > 0 && !anyContainsFold(append(movie.Tags, metadataStrings(resource.Metadata, "import", "tags")...), conditions.Tags) {
		decision.Error = "tag_mismatch"
		return decision
	} else if len(conditions.Tags) > 0 {
		add("tag")
	}
	if len(conditions.Sources) > 0 && !containsFold(conditions.Sources, resource.SourceID) {
		decision.Error = "source_mismatch"
		return decision
	} else if len(conditions.Sources) > 0 {
		add("source")
	}
	if len(conditions.AssetTypes) > 0 && !containsFold(conditions.AssetTypes, resource.AssetType) {
		decision.Error = "asset_type_mismatch"
		return decision
	} else if len(conditions.AssetTypes) > 0 {
		add("asset_type")
	}
	if len(conditions.Quality) > 0 && !intersectsFold(conditions.Quality, resource.Quality) {
		decision.Error = "quality_mismatch"
		return decision
	} else if len(conditions.Quality) > 0 {
		add("quality")
	}
	if len(conditions.Forums) > 0 {
		forum := stringMetadata(resource.Metadata, "import", "forum_id")
		forumType := stringMetadata(resource.Metadata, "import", "forum_type")
		if !containsFold(conditions.Forums, forum) && !containsFold(conditions.Forums, forumType) {
			decision.Error = "forum_mismatch"
			return decision
		}
		add("forum")
	}
	if conditions.Uncensored != nil {
		value, known := boolMetadata(movie.Metadata, "import", "uncensored")
		if !known || value != *conditions.Uncensored {
			decision.Error = "uncensored_mismatch"
			return decision
		}
		add("uncensored")
	}
	if conditions.MinSizeBytes > 0 && resource.SizeBytes < conditions.MinSizeBytes {
		decision.Error = "below_min_size"
		return decision
	} else if conditions.MinSizeBytes > 0 {
		add("min_size")
	}
	if conditions.MaxSizeBytes > 0 && resource.SizeBytes > conditions.MaxSizeBytes {
		decision.Error = "above_max_size"
		return decision
	} else if conditions.MaxSizeBytes > 0 {
		add("max_size")
	}
	if conditions.TitleRegex != "" {
		pattern, err := compileTitle(conditions.TitleRegex)
		if err != nil {
			decision.Error = "invalid_title_regex"
			return decision
		}
		text := truncateText(movie.Title + " " + resource.Name)
		if !pattern.MatchString(text) {
			decision.Error = "title_regex_mismatch"
			return decision
		}
		add("title_regex")
	}
	decision.Matched = true
	return decision
}

func Evaluate(ordered []Rule, movie domain.Movie, resource domain.Resource) []Decision {
	out := make([]Decision, 0, len(ordered))
	for _, rule := range ordered {
		if !rule.Enabled {
			continue
		}
		out = append(out, rule.Evaluate(movie, resource))
	}
	return out
}

// Best returns the first matched rule. Rules are stored in priority order.
func Best(decisions []Decision) *Decision {
	for index := range decisions {
		if decisions[index].Matched {
			return &decisions[index]
		}
	}
	return nil
}

func compileTitle(value string) (*regexp.Regexp, error) {
	if !strings.HasPrefix(value, "(?i)") {
		value = "(?i)" + value
	}
	return regexp.Compile(value)
}

func truncateText(value string) string {
	const max = 8192
	if len(value) > max {
		return value[:max]
	}
	return value
}

func ruleIsUnbounded(conditions Conditions) bool {
	return len(conditions.Codes) == 0 && len(conditions.CodePrefixes) == 0 &&
		len(conditions.Actors) == 0 && len(conditions.Makers) == 0 &&
		len(conditions.Series) == 0 && len(conditions.Tags) == 0 &&
		len(conditions.Sources) == 0 && len(conditions.AssetTypes) == 0 &&
		len(conditions.Quality) == 0 && len(conditions.Forums) == 0 &&
		conditions.Uncensored == nil && conditions.MinSizeBytes == 0 &&
		conditions.MaxSizeBytes == 0 && conditions.TitleRegex == ""
}

func normalizeTarget(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "cd2", "clouddrive2":
		return "clouddrive2"
	default:
		return strings.ToLower(strings.TrimSpace(value))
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

func intersectsFold(left, right []string) bool {
	for _, value := range left {
		if containsFold(right, value) {
			return true
		}
	}
	return false
}

func performerMatches(performers []domain.Performer, wanted []string) bool {
	for _, performer := range performers {
		if containsFold(wanted, performer.Name) {
			return true
		}
	}
	return false
}

func isCollection(resource domain.Resource) bool {
	return stringMetadata(resource.Metadata, "kind") == "collection"
}

func metadataStrings(metadata map[string]any, path ...string) []string {
	value := metadataPath(metadata, path...)
	switch typed := value.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if text, ok := item.(string); ok {
				out = append(out, text)
			}
		}
		return out
	case string:
		if typed != "" {
			return []string{typed}
		}
	}
	return nil
}

func stringMetadata(metadata map[string]any, path ...string) string {
	value, _ := metadataPath(metadata, path...).(string)
	return value
}

func boolMetadata(metadata map[string]any, path ...string) (bool, bool) {
	value, ok := metadataPath(metadata, path...).(bool)
	return value, ok
}

func metadataPath(metadata map[string]any, path ...string) any {
	var current any = metadata
	for _, key := range path {
		object, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		current = object[key]
	}
	return current
}
