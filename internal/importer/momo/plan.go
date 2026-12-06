package momo

import (
	"context"
	"errors"
	"io"
	"sort"
	"strings"

	"mgb-light/internal/domain"
)

type HashPlan struct {
	Infohash             string
	CanonicalRow         int
	CanonicalMagnetIndex int
	PrimaryCode          string
	Codes                []string
	Occurrences          int
}

type ED2KPlan struct {
	Hash               string
	CanonicalRow       int
	CanonicalLinkIndex int
	PrimaryCode        string
	Codes              []string
	Occurrences        int
}

type Plan struct {
	Hashes map[string]*HashPlan
	ED2K   map[string]*ED2KPlan
	Stats  domain.ImportStats
	// WritableSources contains only sources that will receive at least one
	// post. A source seen solely on skipped anomaly rows must never be created
	// or updated by an import.
	WritableSources map[string]struct{}
	// ImportableRows counts records that can persist at least a post or a
	// resource. It drives the explicit "nothing importable" result.
	ImportableRows int

	anomalySampleSet map[int]struct{}
}

// rowSourceID mirrors the source fallback used when the import row is built, so
// the source created for a writable row always matches the post that uses it.
func rowSourceID(row *Row) string {
	if row == nil || strings.TrimSpace(row.SourceSite) == "" {
		return "momo"
	}
	return row.SourceSite
}

// retainNoLinkPost reports whether a record without usable links still carries
// an identifiable Sehuatang post worth keeping. The parser fills Title with the
// code or an untitled placeholder, so only an original title, a valid post URL,
// a body or media count as post information; an id-and-source-only shell does
// not. Other sources are skipped entirely.
func retainNoLinkPost(row *Row) bool {
	if row == nil || !row.NoUsableLinks || strings.TrimSpace(row.ID) == "" {
		return false
	}
	source := strings.ToLower(strings.TrimSpace(row.SourceSite))
	if source != "sehuatang" && !strings.HasPrefix(source, "sehuatang.") {
		return false
	}
	return row.TitleFromSource ||
		row.URLValid ||
		strings.TrimSpace(row.Content) != "" ||
		len(row.Images) > 0 ||
		strings.TrimSpace(row.CoverURL) != ""
}

type canonicalCandidate struct {
	row   int
	index int
	code  string
}

func Analyze(input io.Reader) (*Plan, error) {
	return analyze(context.Background(), input, nil)
}

func analyze(ctx context.Context, input io.Reader, report func(int)) (*Plan, error) {
	defer closeIfPossible(input)
	reader, err := NewReader(input)
	if err != nil {
		return nil, err
	}
	plan := &Plan{
		Hashes:          make(map[string]*HashPlan),
		ED2K:            make(map[string]*ED2KPlan),
		WritableSources: make(map[string]struct{}),
		Stats: domain.ImportStats{
			Skipped:  map[string]int{},
			Degraded: map[string]int{},
		},
		anomalySampleSet: make(map[int]struct{}),
	}
	candidates := make(map[string]canonicalCandidate)
	ed2kCandidates := make(map[string]canonicalCandidate)
	codeSets := make(map[string]map[string]struct{})
	ed2kCodeSets := make(map[string]map[string]struct{})
	var magnetEntries int
	var ed2kEntries int
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		plan.Stats.RowsTotal++
		plan.Stats.RowsAnalyzed++
		plan.Stats.SizeBytesTotal += row.SizeBytes
		for _, warning := range row.Warnings {
			plan.Stats.Degraded[warning]++
		}
		if row.NoUsableLinks {
			// One count per record, in the first pass only. The apply pass reuses
			// this plan and must not add the same anomaly again.
			plan.Stats.Skipped["no_usable_links"]++
			plan.recordAnomalySample(row.RowNumber)
		}
		if len(row.Magnets)+len(row.ED2K) > 0 || retainNoLinkPost(row) {
			plan.ImportableRows++
			plan.WritableSources[rowSourceID(row)] = struct{}{}
		}
		if row.Code == "" {
			plan.Stats.Degraded["no_code_collection"]++
		}
		if len(row.Magnets)+len(row.ED2K) > 1 {
			plan.Stats.Degraded["multi_magnet_row"]++
			if row.Code != "" && !codeInAnyDisplay(row.Code, row.Magnets, row.ED2K) {
				plan.Stats.Degraded["code_dn_mismatch"]++
			}
		}
		for _, magnet := range row.Magnets {
			magnetEntries++
			state, ok := plan.Hashes[magnet.Infohash]
			if !ok {
				state = &HashPlan{Infohash: magnet.Infohash}
				plan.Hashes[magnet.Infohash] = state
			}
			state.Occurrences++
			if row.Code != "" {
				if codeSets[magnet.Infohash] == nil {
					codeSets[magnet.Infohash] = map[string]struct{}{}
				}
				codeSets[magnet.Infohash][row.Code] = struct{}{}
			}
			next := canonicalCandidate{row: row.RowNumber, index: magnet.Index, code: row.Code}
			if betterCanonical(next, candidates[magnet.Infohash]) {
				candidates[magnet.Infohash] = next
			}
		}
		for _, link := range row.ED2K {
			ed2kEntries++
			state, ok := plan.ED2K[link.Hash]
			if !ok {
				state = &ED2KPlan{Hash: link.Hash}
				plan.ED2K[link.Hash] = state
			}
			state.Occurrences++
			if row.Code != "" {
				if ed2kCodeSets[link.Hash] == nil {
					ed2kCodeSets[link.Hash] = map[string]struct{}{}
				}
				ed2kCodeSets[link.Hash][row.Code] = struct{}{}
			}
			next := canonicalCandidate{row: row.RowNumber, index: link.Index, code: row.Code}
			if betterCanonical(next, ed2kCandidates[link.Hash]) {
				ed2kCandidates[link.Hash] = next
			}
		}
		if report != nil && plan.Stats.RowsAnalyzed%1000 == 0 {
			report(plan.Stats.RowsAnalyzed)
		}
	}
	if report != nil && plan.Stats.RowsAnalyzed%1000 != 0 {
		report(plan.Stats.RowsAnalyzed)
	}
	for hash, state := range plan.Hashes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		candidate := candidates[hash]
		state.CanonicalRow = candidate.row
		state.CanonicalMagnetIndex = candidate.index
		state.PrimaryCode = candidate.code
		state.Codes = sortedKeys(codeSets[hash])
		if len(state.Codes) > 1 {
			plan.Stats.Degraded["multi_movie_infohash"]++
		}
	}
	for hash, state := range plan.ED2K {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		candidate := ed2kCandidates[hash]
		state.CanonicalRow = candidate.row
		state.CanonicalLinkIndex = candidate.index
		state.PrimaryCode = candidate.code
		state.Codes = sortedKeys(ed2kCodeSets[hash])
		if len(state.Codes) > 1 {
			plan.Stats.Degraded["multi_movie_ed2k"]++
		}
	}
	plan.Stats.Skipped["duplicate_infohash_global"] = magnetEntries - len(plan.Hashes)
	plan.Stats.Skipped["duplicate_ed2k_global"] = ed2kEntries - len(plan.ED2K)
	plan.Stats.LinksTotal = magnetEntries + ed2kEntries
	plan.Stats.MagnetLinks = magnetEntries
	plan.Stats.ED2KLinks = ed2kEntries
	plan.Stats.DistinctInfohash = len(plan.Hashes)
	plan.Stats.DistinctED2K = len(plan.ED2K)
	plan.Stats.ImportableRows = plan.ImportableRows
	return plan, nil
}

// recordAnomalySample keeps only a bounded, deterministic sample of logical
// row numbers. The full count is tracked in Stats.Skipped.
func (p *Plan) recordAnomalySample(rowNumber int) {
	if len(p.Stats.AnomalyRows) >= domain.MaxImportAnomalySamples {
		return
	}
	if _, exists := p.anomalySampleSet[rowNumber]; exists {
		return
	}
	p.anomalySampleSet[rowNumber] = struct{}{}
	p.Stats.AnomalyRows = append(p.Stats.AnomalyRows, rowNumber)
}

// IsAnomalySample reports whether a row number is inside the bounded sample
// that the apply pass may persist as an import item.
func (p *Plan) IsAnomalySample(rowNumber int) bool {
	if p == nil {
		return false
	}
	_, ok := p.anomalySampleSet[rowNumber]
	return ok
}

func betterCanonical(next, current canonicalCandidate) bool {
	if current.row == 0 {
		return true
	}
	nextCode := strings.TrimSpace(next.code)
	currentCode := strings.TrimSpace(current.code)
	switch {
	case nextCode != "" && currentCode == "":
		return true
	case nextCode == "" && currentCode != "":
		return false
	case nextCode != currentCode:
		return nextCode < currentCode
	case next.row != current.row:
		return next.row < current.row
	default:
		return next.index < current.index
	}
}

func (p *Plan) IsCanonical(infohash string, row, magnetIndex int) bool {
	if p == nil {
		return false
	}
	state, ok := p.Hashes[infohash]
	if !ok {
		return false
	}
	return state.CanonicalRow == row && state.CanonicalMagnetIndex == magnetIndex
}

func (p *Plan) Hash(infohash string) *HashPlan {
	if p == nil {
		return nil
	}
	return p.Hashes[infohash]
}

func (p *Plan) IsCanonicalED2K(hash string, row, linkIndex int) bool {
	if p == nil {
		return false
	}
	state, ok := p.ED2K[hash]
	if !ok {
		return false
	}
	return state.CanonicalRow == row && state.CanonicalLinkIndex == linkIndex
}

func (p *Plan) ED2KHash(hash string) *ED2KPlan {
	if p == nil {
		return nil
	}
	return p.ED2K[hash]
}

func codeInAnyDisplay(code string, magnets []Magnet, links []ED2KLink) bool {
	target := compactCode(code)
	for _, magnet := range magnets {
		if strings.Contains(compactCode(magnet.Display), target) {
			return true
		}
	}
	for _, link := range links {
		if strings.Contains(compactCode(link.Name), target) {
			return true
		}
	}
	return false
}

func compactCode(value string) string {
	value = strings.ToUpper(strings.TrimSpace(value))
	replacer := strings.NewReplacer("-", "", "_", "", " ", "", ".", "", "【", "", "】", "")
	return replacer.Replace(value)
}

func sortedKeys(values map[string]struct{}) []string {
	out := make([]string, 0, len(values))
	for value := range values {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func closeIfPossible(input io.Reader) {
	if closer, ok := input.(io.Closer); ok {
		_ = closer.Close()
	}
}
