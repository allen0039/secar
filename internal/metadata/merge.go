// Package metadata applies provider precedence without overwriting the
// primary catalog. AVBase/AVFan is primary; JavDB and imported MOMO rows are
// fill-only supplements.
package metadata

import (
	"strings"

	"mgb-light/internal/domain"
)

// Merge returns primary with empty fields filled from secondary. Every filled
// field is recorded in metadata.field_authorship. Non-empty primary values are
// never replaced.
func Merge(primary domain.Movie, primaryID string, secondary domain.Movie, secondaryID string) (domain.Movie, []string) {
	out := cloneMovie(primary)
	if out.Metadata == nil {
		out.Metadata = map[string]any{}
	}
	authorship := stringMap(out.Metadata["field_authorship"])
	var filled []string
	set := func(field string, current, candidate string) string {
		if strings.TrimSpace(current) != "" || strings.TrimSpace(candidate) == "" {
			return current
		}
		filled = append(filled, field)
		if secondaryID != "" {
			authorship[field] = secondaryID
		} else if primaryID != "" {
			authorship[field] = primaryID
		}
		return candidate
	}
	out.NormalizedCode = set("normalized_code", out.NormalizedCode, secondary.NormalizedCode)
	out.Title = set("title", out.Title, secondary.Title)
	out.Description = set("description", out.Description, secondary.Description)
	out.ReleaseDate = set("release_date", out.ReleaseDate, secondary.ReleaseDate)
	out.CoverURL = set("cover_url", out.CoverURL, secondary.CoverURL)
	out.Maker = set("maker", out.Maker, secondary.Maker)
	out.Publisher = set("publisher", out.Publisher, secondary.Publisher)
	out.Series = set("series", out.Series, secondary.Series)
	if out.DurationMinutes == 0 && secondary.DurationMinutes > 0 {
		out.DurationMinutes = secondary.DurationMinutes
		filled = append(filled, "duration_minutes")
		authorship["duration_minutes"] = secondaryID
	}
	if out.Rating == 0 && secondary.Rating > 0 {
		out.Rating = secondary.Rating
		filled = append(filled, "rating")
		authorship["rating"] = secondaryID
	}
	if out.RatingCount == 0 && secondary.RatingCount > 0 {
		out.RatingCount = secondary.RatingCount
		filled = append(filled, "rating_count")
		authorship["rating_count"] = secondaryID
	}
	if len(out.Directors) == 0 && len(secondary.Directors) > 0 {
		out.Directors = append([]string(nil), secondary.Directors...)
		filled = append(filled, "directors")
		authorship["directors"] = secondaryID
	}
	if len(out.Performers) == 0 && len(secondary.Performers) > 0 {
		out.Performers = append([]domain.Performer(nil), secondary.Performers...)
		filled = append(filled, "performers")
		authorship["performers"] = secondaryID
	}
	originalTags := len(out.Tags)
	out.Tags = unionStrings(out.Tags, secondary.Tags)
	if len(out.Tags) > originalTags {
		filled = append(filled, "tags")
		if secondaryID != "" {
			authorship["tags"] = secondaryID
		}
	}
	if len(out.ParseWarnings) == 0 && len(secondary.ParseWarnings) > 0 {
		out.ParseWarnings = append([]string(nil), secondary.ParseWarnings...)
	}
	for key, value := range secondary.Metadata {
		if key == "field_authorship" || key == "import" {
			continue
		}
		if _, exists := out.Metadata[key]; !exists {
			out.Metadata[key] = value
		}
	}
	if secondaryAuthorship := stringMap(secondary.Metadata["field_authorship"]); len(secondaryAuthorship) > 0 {
		for field, provider := range secondaryAuthorship {
			if _, exists := authorship[field]; !exists {
				authorship[field] = provider
			}
		}
	}
	for field, value := range map[string]string{
		"title": out.Title, "description": out.Description, "release_date": out.ReleaseDate,
		"cover_url": out.CoverURL, "maker": out.Maker, "publisher": out.Publisher,
		"series": out.Series,
	} {
		if strings.TrimSpace(value) != "" {
			if _, exists := authorship[field]; !exists && primaryID != "" {
				authorship[field] = primaryID
			}
		}
	}
	out.Metadata["field_authorship"] = stringAnyMap(authorship)
	return out, filled
}

func cloneMovie(movie domain.Movie) domain.Movie {
	out := movie
	out.Directors = append([]string(nil), movie.Directors...)
	out.Performers = append([]domain.Performer(nil), movie.Performers...)
	out.Tags = append([]string(nil), movie.Tags...)
	out.ParseWarnings = append([]string(nil), movie.ParseWarnings...)
	out.Metadata = cloneAnyMap(movie.Metadata)
	return out
}

func cloneAnyMap(values map[string]any) map[string]any {
	if values == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(values))
	for key, value := range values {
		switch typed := value.(type) {
		case map[string]any:
			out[key] = cloneAnyMap(typed)
		case map[string]string:
			out[key] = stringAnyMap(typed)
		default:
			out[key] = value
		}
	}
	return out
}

func stringMap(value any) map[string]string {
	out := map[string]string{}
	switch typed := value.(type) {
	case map[string]string:
		for key, item := range typed {
			out[key] = item
		}
	case map[string]any:
		for key, item := range typed {
			if text, ok := item.(string); ok {
				out[key] = text
			}
		}
	}
	return out
}

func stringAnyMap(values map[string]string) map[string]any {
	out := make(map[string]any, len(values))
	for key, value := range values {
		out[key] = value
	}
	return out
}

func unionStrings(left, right []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, values := range [][]string{left, right} {
		for _, value := range values {
			value = strings.TrimSpace(value)
			if value != "" && !seen[value] {
				seen[value] = true
				out = append(out, value)
			}
		}
	}
	return out
}
