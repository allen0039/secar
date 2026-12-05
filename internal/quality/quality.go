// Package quality classifies resources and Emby library items into the default
// four-step version ladder used by the Emby upgrade engine.
//
// The ladder deliberately excludes 4K: resolution is recorded for display only
// and never raises the tier by itself.
package quality

import (
	"regexp"
	"strconv"
	"strings"

	"mgb-light/internal/domain"
)

// Tier is the default version ladder. The numeric order is also the upgrade
// order: a higher tier always supersedes a lower one.
type Tier int

const (
	TierUnknown Tier = iota
	TierBase
	TierZhSub
	TierUncensored
	TierUncensoredZhSub
)

// ParseTier accepts both the canonical slugs returned by String and the numeric
// values stored in the database.
func ParseTier(value string) Tier {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "base", "1":
		return TierBase
	case "zh_sub", "zhsub", "zh-sub", "2":
		return TierZhSub
	case "uncensored", "3":
		return TierUncensored
	case "uncensored_zh_sub", "uncensored+zhsub", "uncensored-zh-sub", "4":
		return TierUncensoredZhSub
	default:
		return TierUnknown
	}
}

func (t Tier) String() string {
	switch t {
	case TierBase:
		return "base"
	case TierZhSub:
		return "zh_sub"
	case TierUncensored:
		return "uncensored"
	case TierUncensoredZhSub:
		return "uncensored_zh_sub"
	default:
		return "unknown"
	}
}

// TierLabel is the Chinese label shown in the console and changelog.
func TierLabel(t Tier) string {
	switch t {
	case TierBase:
		return "普通版"
	case TierZhSub:
		return "中文字幕"
	case TierUncensored:
		return "无码破解"
	case TierUncensoredZhSub:
		return "无码破解+中字"
	default:
		return "未识别"
	}
}

// Profile is the version fingerprint computed for a resource or Emby item.
type Profile struct {
	Tier         Tier     `json:"tier"`
	HasZhSub     bool     `json:"has_zh_sub"`
	IsUncensored bool     `json:"is_uncensored"`
	IsStrm       bool     `json:"is_strm"`
	Resolution   string   `json:"resolution,omitempty"`
	Signals      []string `json:"signals,omitempty"`
}

var (
	zhSubExplicit = regexp.MustCompile(`(?i)(中文字幕|中字|简中|繁中|简体中文|繁体中文|内嵌字幕|字幕组|chs|cht)`)
	zhSubSuffix   = regexp.MustCompile(`(?i)[-_]c([^a-z0-9]|$)`)

	uncensoredExplicit = regexp.MustCompile(`(?i)(无码|破解|流出|步兵|uncensored|leaked|crack)`)
	uncensoredSuffixUC = regexp.MustCompile(`(?i)[-_]uc([^a-z0-9]|$)`)
	uncensoredSuffixU  = regexp.MustCompile(`(?i)[-_]u([^a-z0-9]|$)`)

	// versionedTierZhSub recognises the isolated upgrade folders written by
	// VersionedCD2Path, including folders with a delivery-specific suffix such
	// as v2_zh_sub_ab12cd34. Without this signal an Emby item living at
	// .../v2_zh_sub/ would be classified as the base tier during a library
	// sync, and the upgrade verification could never confirm the new version.
	versionedTierZhSub = regexp.MustCompile(`(?i)(^|[/\\])v[24]_(uncensored_)?zh_sub(_[a-z0-9]+)?([/\\]|$)`)

	resolution4K   = regexp.MustCompile(`(?i)(^|[^0-9a-z])(4k|2160p|uhd)([^0-9a-z]|$)`)
	resolution1080 = regexp.MustCompile(`(?i)(^|[^0-9a-z])(1080p|fhd)([^0-9a-z]|$)`)
	resolution720  = regexp.MustCompile(`(?i)(^|[^0-9a-z])(720p|hd)([^0-9a-z]|$)`)
)

// ClassifyResource inspects a collected resource together with the movie it is
// linked to. It combines explicit subtitles/import metadata with filename and
// body keywords, because different sources expose different signals.
func ClassifyResource(movie domain.Movie, resource domain.Resource) Profile {
	profile := Profile{}
	text := strings.Join([]string{
		resource.Name,
		movie.Title,
		resource.BodyText,
	}, "\n")

	for _, subtitle := range resource.Subtitles {
		if subtitleLooksChinese(subtitle) {
			profile.HasZhSub = true
			profile.Signals = appendSignal(profile.Signals, "字幕："+strings.TrimSpace(subtitle))
			break
		}
	}
	if subtitles, ok := importValues(movie, resource, "subtitles"); ok {
		for _, value := range stringList(subtitles) {
			if subtitleLooksChinese(value) {
				profile.HasZhSub = true
				profile.Signals = appendSignal(profile.Signals, "导入标记：中文字幕")
				break
			}
		}
	}
	forumID := strings.TrimSpace(importString(movie, resource, "forum_id"))
	switch forumID {
	case "103":
		profile.HasZhSub = true
		profile.Signals = appendSignal(profile.Signals, "色花堂中字板块")
	case "36", "38":
		profile.IsUncensored = true
		profile.Signals = appendSignal(profile.Signals, "色花堂无码板块")
	}
	if uncensored, ok := importValue(movie, resource, "uncensored"); ok && truthy(uncensored) {
		profile.IsUncensored = true
		profile.Signals = appendSignal(profile.Signals, "导入标记：无码")
	}

	if zhSubSuffix.MatchString(text) {
		profile.HasZhSub = true
		profile.Signals = appendSignal(profile.Signals, "命名后缀 -C")
	}
	if zhSubExplicit.MatchString(text) {
		profile.HasZhSub = true
		profile.Signals = appendSignal(profile.Signals, "中文字幕关键词")
	}
	if uncensoredSuffixUC.MatchString(text) {
		profile.IsUncensored = true
		profile.HasZhSub = true
		profile.Signals = appendSignal(profile.Signals, "命名后缀 -UC")
	}
	if uncensoredSuffixU.MatchString(text) {
		profile.IsUncensored = true
		profile.Signals = appendSignal(profile.Signals, "命名后缀 -U")
	}
	if uncensoredExplicit.MatchString(text) {
		profile.IsUncensored = true
		profile.Signals = appendSignal(profile.Signals, "无码破解关键词")
	}

	profile.Resolution = detectResolution(text)
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(resource.Name)), ".strm") {
		profile.IsStrm = true
		profile.Signals = appendSignal(profile.Signals, ".strm 条目")
	}
	profile.Tier = tierFor(profile.HasZhSub, profile.IsUncensored)
	return profile
}

// ClassifyEmbyItem reads the four independent signals Emby exposes: media
// streams, paths/filenames, tags/genres and the .strm marker.
func ClassifyEmbyItem(item domain.EmbyItem) Profile {
	profile := Profile{}
	parts := []string{item.Name, item.Path}
	for _, source := range item.MediaSources {
		parts = append(parts, source.Name, source.Path)
		for _, stream := range source.MediaStreams {
			if strings.EqualFold(strings.TrimSpace(stream.Type), "Subtitle") {
				if streamLooksChinese(stream) {
					profile.HasZhSub = true
					profile.Signals = appendSignal(profile.Signals, "媒体流字幕")
				}
				continue
			}
			if strings.EqualFold(strings.TrimSpace(stream.Type), "Video") && stream.Height > 0 {
				if resolution := resolutionForHeight(stream.Height); resolution != "" {
					profile.Resolution = resolution
				}
			}
		}
		if strings.HasSuffix(strings.ToLower(strings.TrimSpace(source.Path)), ".strm") {
			profile.IsStrm = true
		}
	}
	parts = append(parts, item.Tags...)
	parts = append(parts, item.Genres...)
	text := strings.Join(parts, "\n")

	if item.IsStrm || strings.HasSuffix(strings.ToLower(strings.TrimSpace(item.Path)), ".strm") {
		profile.IsStrm = true
	}
	if profile.IsStrm {
		profile.Signals = appendSignal(profile.Signals, ".strm 条目")
	}
	if zhSubSuffix.MatchString(text) || zhSubExplicit.MatchString(text) {
		profile.HasZhSub = true
		profile.Signals = appendSignal(profile.Signals, "文件名或标签含中字")
	}
	if versionedTierZhSub.MatchString(text) {
		profile.HasZhSub = true
		profile.Signals = appendSignal(profile.Signals, "版本隔离目录：中字")
	}
	if uncensoredSuffixUC.MatchString(text) {
		profile.IsUncensored = true
		profile.HasZhSub = true
		profile.Signals = appendSignal(profile.Signals, "命名后缀 -UC")
	}
	if uncensoredSuffixU.MatchString(text) || uncensoredExplicit.MatchString(text) {
		profile.IsUncensored = true
		profile.Signals = appendSignal(profile.Signals, "文件名或标签含无码破解")
	}
	if profile.Resolution == "" {
		profile.Resolution = detectResolution(text)
	}
	profile.Tier = tierFor(profile.HasZhSub, profile.IsUncensored)
	return profile
}

func tierFor(hasZhSub, isUncensored bool) Tier {
	switch {
	case hasZhSub && isUncensored:
		return TierUncensoredZhSub
	case isUncensored:
		return TierUncensored
	case hasZhSub:
		return TierZhSub
	default:
		return TierBase
	}
}

func subtitleLooksChinese(value string) bool {
	lower := strings.ToLower(strings.TrimSpace(value))
	if lower == "" {
		return false
	}
	switch lower {
	case "chi", "zho", "zh", "chs", "cht", "cmn", "zh-cn", "zh-tw", "zh-hans", "zh-hant", "chinese":
		return true
	}
	return zhSubExplicit.MatchString(value)
}

func streamLooksChinese(stream domain.EmbyMediaStream) bool {
	switch strings.ToLower(strings.TrimSpace(stream.Language)) {
	case "chi", "zho", "zh", "chs", "cht", "cmn":
		return true
	}
	text := stream.Title + "\n" + stream.DisplayTitle
	return zhSubExplicit.MatchString(text)
}

func resolutionForHeight(height int) string {
	switch {
	case height >= 2160:
		return "4K"
	case height >= 1080:
		return "1080p"
	case height >= 720:
		return "720p"
	default:
		return ""
	}
}

func detectResolution(text string) string {
	switch {
	case resolution4K.MatchString(text):
		return "4K"
	case resolution1080.MatchString(text):
		return "1080p"
	case resolution720.MatchString(text):
		return "720p"
	default:
		return ""
	}
}

func appendSignal(signals []string, value string) []string {
	value = strings.TrimSpace(value)
	if value == "" {
		return signals
	}
	for _, existing := range signals {
		if existing == value {
			return signals
		}
	}
	return append(signals, value)
}

func importValue(movie domain.Movie, resource domain.Resource, key string) (any, bool) {
	for _, metadata := range []map[string]any{resource.Metadata, movie.Metadata} {
		if metadata == nil {
			continue
		}
		raw, ok := metadata["import"]
		if !ok {
			continue
		}
		switch typed := raw.(type) {
		case map[string]any:
			if value, ok := typed[key]; ok {
				return value, true
			}
		case map[string]string:
			if value, ok := typed[key]; ok {
				return value, true
			}
		}
	}
	return nil, false
}

func importValues(movie domain.Movie, resource domain.Resource, key string) (any, bool) {
	return importValue(movie, resource, key)
}

func importString(movie domain.Movie, resource domain.Resource, key string) string {
	return strings.TrimSpace(numberText(importValueOrNil(movie, resource, key)))
}

func importValueOrNil(movie domain.Movie, resource domain.Resource, key string) any {
	value, ok := importValue(movie, resource, key)
	if !ok {
		return nil
	}
	return value
}

func numberText(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(typed)
	default:
		return ""
	}
}

func stringList(value any) []string {
	switch typed := value.(type) {
	case string:
		return []string{typed}
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
				out = append(out, text)
			}
		}
		return out
	default:
		if text := numberText(value); text != "" {
			return []string{text}
		}
		return nil
	}
}

func truthy(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		switch strings.ToLower(strings.TrimSpace(typed)) {
		case "1", "true", "yes", "on", "是":
			return true
		}
	case float64:
		return typed != 0
	case int:
		return typed != 0
	case int64:
		return typed != 0
	}
	return false
}
