package match

import (
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"mgb-light/internal/domain"
)

var (
	fc2CodePattern = regexp.MustCompile(`(?i)\bFC2[\s_-]*PPV[\s_-]*\d{5,}\b`)
	genericCode    = regexp.MustCompile(`(?i)[A-Z]{2,12}[-_]?\d{2,7}`)
	fc2Normalize   = regexp.MustCompile(`(?i)^FC2[\s_-]*PPV[\s_-]*(\d+)$`)
	lettersDigits  = regexp.MustCompile(`(?i)^([A-Z]{2,12})[\s_-]?(\d{2,7})$`)
	prefixNumber   = regexp.MustCompile(`(?i)^([A-Z0-9]{2,12})[\s_-]+(\d{2,7})$`)
	leadingLetters = regexp.MustCompile(`^[A-Za-z]+`)
	excludedPrefix = map[string]bool{
		"PT": true, "MP": true, "HD": true, "FHD": true, "UHD": true,
		"WEB": true, "DL": true, "CD": true, "HEVC": true, "AVC": true,
		"X264": true, "X265": true, "H264": true, "H265": true,
		"AAC": true, "DTS": true, "DD": true, "FPS": true, "PIX": true,
	}
	collectionTerms = []string{
		"合集", "合辑", "精选", "多部", "总集篇", "総集編", "完全版",
	}
	collectionWords = regexp.MustCompile(`(?i)\b(?:collection|complete|compilation|anthology|best[\s_-]+of)\b`)
)

type span struct{ start, end int }

func NormalizeCode(raw string) string {
	code := strings.TrimSpace(raw)
	code = strings.TrimFunc(code, func(r rune) bool {
		switch r {
		case '[', ']', '(', ')', '{', '}', '<', '>', '【', '】', '［', '］':
			return true
		}
		return unicode.IsSpace(r)
	})
	code = strings.NewReplacer(
		"−", "-", "–", "-", "—", "-", "－", "-", "＿", "-", "_", "-", "\u3000", " ",
	).Replace(code)
	code = strings.ToUpper(strings.TrimSpace(code))
	code = strings.Join(strings.Fields(code), "")
	if code == "" {
		return ""
	}
	if captures := fc2Normalize.FindStringSubmatch(code); len(captures) == 2 {
		return "FC2-PPV-" + captures[1]
	}
	if captures := lettersDigits.FindStringSubmatch(code); len(captures) == 3 {
		return captures[1] + "-" + captures[2]
	}
	if captures := prefixNumber.FindStringSubmatch(code); len(captures) == 3 {
		return captures[1] + "-" + captures[2]
	}
	return code
}

// ExtractCodes finds normalized production codes without treating common
// resolution/duration markers (1080P, PT150M, H265) as movie numbers.
func ExtractCodes(text string) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	type found struct {
		start int
		code  string
	}
	var matches []found
	var spans []span
	for _, index := range fc2CodePattern.FindAllStringIndex(text, -1) {
		matches = append(matches, found{start: index[0], code: NormalizeCode(text[index[0]:index[1]])})
		spans = append(spans, span{start: index[0], end: index[1]})
	}
	for _, index := range genericCode.FindAllStringIndex(text, -1) {
		if overlaps(spans, index[0], index[1]) {
			continue
		}
		if index[0] > 0 && isASCIICodeChar(text[index[0]-1]) {
			continue
		}
		if index[1] < len(text) && text[index[1]] >= '0' && text[index[1]] <= '9' {
			continue
		}
		raw := text[index[0]:index[1]]
		prefix := leadingLetters.FindString(raw)
		if excludedPrefix[strings.ToUpper(prefix)] {
			continue
		}
		matches = append(matches, found{start: index[0], code: NormalizeCode(raw)})
		spans = append(spans, span{start: index[0], end: index[1]})
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].start < matches[j].start })
	seen := make(map[string]bool)
	var codes []string
	for _, item := range matches {
		if item.code != "" && !seen[item.code] {
			seen[item.code] = true
			codes = append(codes, item.code)
		}
	}
	return codes
}

func overlaps(spans []span, start, end int) bool {
	for _, match := range spans {
		if start < match.end && end > match.start {
			return true
		}
	}
	return false
}

func isASCIICodeChar(value byte) bool {
	return (value >= 'a' && value <= 'z') || (value >= 'A' && value <= 'Z') ||
		(value >= '0' && value <= '9')
}

type ScoreOptions struct {
	AutoThreshold     int
	CollectionPenalty int
}

func DefaultScoreOptions() ScoreOptions {
	return ScoreOptions{AutoThreshold: 95, CollectionPenalty: 40}
}

func ScoreCandidate(movie domain.Movie, resource domain.Resource, opts ScoreOptions) domain.Candidate {
	if opts.AutoThreshold <= 0 {
		opts.AutoThreshold = 95
	}
	if opts.CollectionPenalty <= 0 {
		opts.CollectionPenalty = 40
	}
	code := NormalizeCode(movie.NormalizedCode)
	titleCodes := ExtractCodes(resource.Name)
	secondaryCodes := ExtractCodes(strings.Join([]string{
		resource.BodyText, resource.Attachment,
	}, "\n"))
	allCodes := uniqueCodes(titleCodes, secondaryCodes)
	if len(allCodes) > 1 {
		return domain.Candidate{
			Resource: resource,
			Reason:   "ambiguous_codes",
			Status:   domain.MatchRejected,
		}
	}

	score := 0
	reason := "no_match"
	switch {
	case containsCode(titleCodes, code):
		score, reason = 100, "exact_code_title"
	case len(titleCodes) > 0 && !containsCode(titleCodes, code):
		score, reason = 40, "conflicting_code"
	case containsCode(secondaryCodes, code):
		score, reason = 95, "exact_code_body_or_attachment"
	default:
		similarity := titleSimilarity(movie.Title, resource.Name)
		metadata := metadataMatch(movie, resource)
		switch {
		case similarity >= 0.45 && metadata:
			score = 70 + int(similarity*24)
			if score > 94 {
				score = 94
			}
			reason = "fuzzy_title_metadata"
		case similarity >= 0.45:
			score = 40 + int(similarity*25)
			if score > 69 {
				score = 69
			}
			reason = "fuzzy_title_only"
		default:
			score = int(similarity * 40)
			reason = "no_match"
		}
	}
	if isCollection(resource.Name, resource.BodyText, resource.Attachment) {
		score -= opts.CollectionPenalty
		if score < 0 {
			score = 0
		}
		reason = "collection_downweight"
	}
	return domain.Candidate{
		Resource: resource, Score: score, Reason: reason,
		Status: statusForScore(score, opts.AutoThreshold, reason),
	}
}

func statusForScore(score, threshold int, reason string) domain.MatchStatus {
	switch {
	case reason == "collection_downweight" || reason == "ambiguous_codes":
		return domain.MatchRejected
	case score >= threshold:
		return domain.MatchAutomatic
	case score >= 70:
		return domain.MatchReview
	default:
		return domain.MatchRejected
	}
}

func uniqueCodes(groups ...[]string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, group := range groups {
		for _, code := range group {
			if code != "" && !seen[code] {
				seen[code] = true
				out = append(out, code)
			}
		}
	}
	return out
}

func ScoreAll(movie domain.Movie, resources []domain.Resource, opts ScoreOptions) []domain.Candidate {
	type scoredResource struct {
		candidate domain.Candidate
		keep      bool
	}
	scored := make([]scoredResource, len(resources))
	parents := make([]int, len(resources))
	for index, resource := range resources {
		candidate := ScoreCandidate(movie, resource, opts)
		scored[index] = scoredResource{
			candidate: candidate,
			keep:      candidate.Score != 0 || candidate.Reason != "no_match",
		}
		parents[index] = index
	}

	var find func(int) int
	find = func(index int) int {
		if parents[index] != index {
			parents[index] = find(parents[index])
		}
		return parents[index]
	}
	union := func(left, right int) {
		leftRoot, rightRoot := find(left), find(right)
		if leftRoot == rightRoot {
			return
		}
		if leftRoot < rightRoot {
			parents[rightRoot] = leftRoot
		} else {
			parents[leftRoot] = rightRoot
		}
	}
	firstByKey := make(map[string]int)
	for index, resource := range resources {
		for _, key := range resourceIdentityKeys(resource) {
			if first, exists := firstByKey[key]; exists {
				union(first, index)
				continue
			}
			firstByKey[key] = index
		}
	}

	var candidates []domain.Candidate
	byRoot := make(map[int]int)
	for index, item := range scored {
		if !item.keep {
			continue
		}
		root := find(index)
		if candidateIndex, exists := byRoot[root]; exists {
			if item.candidate.Score > candidates[candidateIndex].Score {
				candidates[candidateIndex] = item.candidate
			}
			continue
		}
		byRoot[root] = len(candidates)
		candidates = append(candidates, item.candidate)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].Score == candidates[j].Score {
			if candidates[i].Resource.PublishedAt != candidates[j].Resource.PublishedAt {
				return candidates[i].Resource.PublishedAt > candidates[j].Resource.PublishedAt
			}
			if candidates[i].Resource.ID != candidates[j].Resource.ID {
				return candidates[i].Resource.ID < candidates[j].Resource.ID
			}
			return candidates[i].Resource.Name < candidates[j].Resource.Name
		}
		return candidates[i].Score > candidates[j].Score
	})
	return candidates
}

func resourceIdentityKeys(resource domain.Resource) []string {
	var keys []string
	add := func(prefix, value string) {
		if value = strings.ToLower(strings.TrimSpace(value)); value != "" {
			keys = append(keys, prefix+value)
		}
	}
	add("btih:", resource.Infohash)
	add("ed2k:", resource.ED2KHash)
	add("sha1:", resource.TorrentSHA1)
	add("uri:", resource.URIHash)
	if len(keys) == 0 {
		keys = append(keys, "name:"+strings.TrimSpace(resource.Name))
	}
	return keys
}

func containsCode(codes []string, code string) bool {
	for _, item := range codes {
		if item == code {
			return true
		}
	}
	return false
}

func isCollection(values ...string) bool {
	lower := strings.ToLower(strings.Join(values, "\n"))
	for _, term := range collectionTerms {
		if strings.Contains(lower, term) {
			return true
		}
	}
	return collectionWords.MatchString(lower)
}

var titleNoise = regexp.MustCompile(`(?i)\b(1080p|2160p|720p|4k|uhd|fhd|hd|web[- ]?dl|bluray|bdrip|hdtv|hevc|x264|x265|h264|h265|aac|chs|cht|cn|中字|字幕)\b`)

func titleSimilarity(movieTitle, resourceTitle string) float64 {
	a := normalizeTitle(movieTitle)
	b := normalizeTitle(resourceTitle)
	if a == "" || b == "" {
		return 0
	}
	if a == b {
		return 1
	}
	return dice(trigrams(a), trigrams(b))
}

func normalizeTitle(value string) string {
	codes := ExtractCodes(value)
	for _, code := range codes {
		value = strings.ReplaceAll(strings.ToUpper(value), code, " ")
	}
	value = titleNoise.ReplaceAllString(value, " ")
	var builder strings.Builder
	lastSpace := true
	for _, r := range strings.ToLower(value) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			builder.WriteRune(r)
			lastSpace = false
			continue
		}
		if !lastSpace {
			builder.WriteByte(' ')
			lastSpace = true
		}
	}
	return strings.TrimSpace(builder.String())
}

func trigrams(value string) []string {
	runes := []rune(value)
	if len(runes) <= 2 {
		return []string{value}
	}
	out := make([]string, 0, len(runes)-2)
	for i := 0; i+3 <= len(runes); i++ {
		out = append(out, string(runes[i:i+3]))
	}
	return out
}

func dice(a, b []string) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	counts := make(map[string]int, len(a))
	for _, item := range a {
		counts[item]++
	}
	overlap := 0
	for _, item := range b {
		if counts[item] > 0 {
			counts[item]--
			overlap++
		}
	}
	return 2 * float64(overlap) / float64(len(a)+len(b))
}

func metadataMatch(movie domain.Movie, resource domain.Resource) bool {
	haystack := strings.ToLower(resource.Name + "\n" + resource.BodyText + "\n" + resource.Attachment)
	for _, performer := range movie.Performers {
		if performer.Name != "" && strings.Contains(haystack, strings.ToLower(performer.Name)) {
			return true
		}
	}
	if movie.ReleaseDate != "" {
		releaseDate, ok := parseReleaseDate(movie.ReleaseDate)
		if ok {
			variants := []string{
				releaseDate.Format("2006-01-02"),
				releaseDate.Format("01/02/2006"),
			}
			if titleSimilarity(movie.Title, resource.Name) >= 0.65 {
				variants = append(variants, releaseDate.Format("2006"))
			}
			for _, variant := range variants {
				if variant != "" && strings.Contains(haystack, strings.ToLower(variant)) {
					return true
				}
			}
		}
	}
	return false
}

func parseReleaseDate(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	for _, layout := range []string{"2006-01-02", time.RFC3339} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}
