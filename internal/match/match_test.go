package match

import (
	"testing"

	"mgb-light/internal/domain"
)

func TestNormalizeCodeVariants(t *testing.T) {
	cases := map[string]string{
		"EBWH-361":        "EBWH-361",
		"EBWH361":         "EBWH-361",
		"[EBWH-361]":      "EBWH-361",
		"  ebwh 361  ":    "EBWH-361",
		"【EBWH-361】":      "EBWH-361",
		"FC2-PPV-1234567": "FC2-PPV-1234567",
		"FC2PPV-1234567":  "FC2-PPV-1234567",
		"fc2ppv1234567":   "FC2-PPV-1234567",
	}
	for input, want := range cases {
		if got := NormalizeCode(input); got != want {
			t.Errorf("NormalizeCode(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestExtractCodes(t *testing.T) {
	codes := ExtractCodes("[EBWH-361] title 1080p H265 PT150M and FC2PPV-7654321")
	if len(codes) != 2 || codes[0] != "EBWH-361" || codes[1] != "FC2-PPV-7654321" {
		t.Fatalf("codes = %#v", codes)
	}
	if len(ExtractCodes("1080p 2160p H265 AVC1 PT150M")) != 0 {
		t.Fatalf("noise extracted as code: %#v", ExtractCodes("1080p 2160p H265 AVC1 PT150M"))
	}
}

func testMovie() domain.Movie {
	return domain.Movie{
		NormalizedCode: "EBWH-361",
		Title:          "Beautiful Teacher Story",
		ReleaseDate:    "2026-09-11",
		Performers:     []domain.Performer{{Name: "Alice Example", Gender: "female"}},
	}
}

func TestExactTitleScore100(t *testing.T) {
	candidate := ScoreCandidate(testMovie(), domain.Resource{
		SourceID:  "sehuatang",
		AssetType: "magnet",
		Name:      "[EBWH-361] Beautiful Teacher Story 1080p",
	}, DefaultScoreOptions())
	if candidate.Score != 100 || candidate.Reason != "exact_code_title" || candidate.Status != domain.MatchAutomatic {
		t.Fatalf("candidate = %#v", candidate)
	}
}

func TestExactBodyOrAttachmentScore95(t *testing.T) {
	candidate := ScoreCandidate(testMovie(), domain.Resource{
		SourceID:  "sehuatang",
		AssetType: "torrent_file",
		Name:      "unrelated title",
		BodyText:  "release EBWH361 here",
	}, DefaultScoreOptions())
	if candidate.Score != 95 || candidate.Reason != "exact_code_body_or_attachment" || candidate.Status != domain.MatchAutomatic {
		t.Fatalf("candidate = %#v", candidate)
	}
}

func TestFuzzyMetadataReviewAndTitleOnlyRejected(t *testing.T) {
	withMetadata := ScoreCandidate(testMovie(), domain.Resource{
		SourceID:  "sehuatang",
		AssetType: "magnet",
		Name:      "Beautiful Teacher Story 1080p",
		BodyText:  "cast Alice Example",
	}, DefaultScoreOptions())
	if withMetadata.Score < 70 || withMetadata.Score > 94 || withMetadata.Status != domain.MatchReview || withMetadata.Reason != "fuzzy_title_metadata" {
		t.Fatalf("metadata fuzzy = %#v", withMetadata)
	}
	titleOnly := ScoreCandidate(testMovie(), domain.Resource{
		SourceID:  "sehuatang",
		AssetType: "magnet",
		Name:      "Beautiful Teacher Story 1080p",
	}, DefaultScoreOptions())
	if titleOnly.Score >= 70 || titleOnly.Status != domain.MatchRejected || titleOnly.Reason != "fuzzy_title_only" {
		t.Fatalf("title-only fuzzy = %#v", titleOnly)
	}
}

func TestCollectionDownweight(t *testing.T) {
	candidate := ScoreCandidate(testMovie(), domain.Resource{
		SourceID:  "sehuatang",
		AssetType: "magnet",
		Name:      "[EBWH-361] 精选合集 Complete Collection 1080p",
	}, DefaultScoreOptions())
	if candidate.Score >= 70 || candidate.Status != domain.MatchRejected || candidate.Reason != "collection_downweight" {
		t.Fatalf("collection candidate = %#v", candidate)
	}
}

func TestConflictingCodeRejected(t *testing.T) {
	candidate := ScoreCandidate(testMovie(), domain.Resource{
		SourceID:  "sehuatang",
		AssetType: "magnet",
		Name:      "[OTHER-999] Beautiful Teacher Story",
		BodyText:  "unrelated release",
	}, DefaultScoreOptions())
	if candidate.Score >= 70 || candidate.Reason != "conflicting_code" {
		t.Fatalf("candidate = %#v", candidate)
	}
}

func TestAutoThresholdBoundary(t *testing.T) {
	movie := testMovie()
	resource := domain.Resource{Name: "[EBWH-361] title"}
	at95 := ScoreCandidate(movie, resource, ScoreOptions{AutoThreshold: 95})
	if at95.Score != 100 || at95.Status != domain.MatchAutomatic {
		t.Fatalf("threshold 95 = %#v", at95)
	}
	at101 := ScoreCandidate(movie, resource, ScoreOptions{AutoThreshold: 101})
	if at101.Status != domain.MatchReview {
		t.Fatalf("score below custom threshold must review: %#v", at101)
	}
}

func TestDocumentedThresholdBoundaries(t *testing.T) {
	movie := testMovie()

	exactTitle := ScoreCandidate(movie, domain.Resource{Name: "[EBWH-361] title"}, DefaultScoreOptions())
	if exactTitle.Score != 100 || exactTitle.Status != domain.MatchAutomatic || exactTitle.Reason != "exact_code_title" {
		t.Fatalf("exact title boundary = %#v", exactTitle)
	}

	exactSecondary := ScoreCandidate(movie, domain.Resource{
		Name:     "pack title",
		BodyText: "release EBWH361 here",
	}, DefaultScoreOptions())
	if exactSecondary.Score != 95 || exactSecondary.Status != domain.MatchAutomatic || exactSecondary.Reason != "exact_code_body_or_attachment" {
		t.Fatalf("95-point boundary = %#v", exactSecondary)
	}

	at96 := ScoreCandidate(movie, domain.Resource{
		Name:     "pack title",
		BodyText: "release EBWH361 here",
	}, ScoreOptions{AutoThreshold: 96})
	if at96.Score != 95 || at96.Status != domain.MatchReview {
		t.Fatalf("95 below custom threshold = %#v", at96)
	}

	fuzzy94 := ScoreCandidate(movie, domain.Resource{
		Name:     movie.Title,
		BodyText: "cast Alice Example",
	}, DefaultScoreOptions())
	if fuzzy94.Score != 94 || fuzzy94.Status != domain.MatchReview || fuzzy94.Reason != "fuzzy_title_metadata" {
		t.Fatalf("94-point boundary = %#v", fuzzy94)
	}
}

func TestExplicitReviewThresholdBoundaries(t *testing.T) {
	cases := []struct {
		score  int
		status domain.MatchStatus
	}{
		{score: 100, status: domain.MatchAutomatic},
		{score: 95, status: domain.MatchAutomatic},
		{score: 94, status: domain.MatchReview},
		{score: 70, status: domain.MatchReview},
		{score: 69, status: domain.MatchRejected},
	}
	for _, testCase := range cases {
		if got := statusForScore(testCase.score, 95, "fuzzy_title_metadata"); got != testCase.status {
			t.Errorf("statusForScore(%d) = %q, want %q", testCase.score, got, testCase.status)
		}
	}
}

func TestAmbiguousCodesNeverAutoMatch(t *testing.T) {
	cases := []struct {
		name     string
		resource domain.Resource
	}{
		{
			name: "title",
			resource: domain.Resource{
				Name: "[EBWH-361] bundle [OTHER-999]",
			},
		},
		{
			name: "body",
			resource: domain.Resource{
				Name:     "bundle release",
				BodyText: "contains EBWH-361 and OTHER-999",
			},
		},
		{
			name: "title and body",
			resource: domain.Resource{
				Name:     "[EBWH-361] release",
				BodyText: "also includes OTHER-999",
			},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			candidate := ScoreCandidate(testMovie(), testCase.resource, DefaultScoreOptions())
			if candidate.Status == domain.MatchAutomatic || candidate.Score >= 95 ||
				candidate.Reason != "ambiguous_codes" || candidate.Status != domain.MatchRejected {
				t.Fatalf("ambiguous candidate = %#v", candidate)
			}
		})
	}
}

func TestMissingCodeCandidateCannotAutoMatch(t *testing.T) {
	movie := testMovie()
	candidate := ScoreCandidate(movie, domain.Resource{
		Name:     movie.Title,
		BodyText: "cast Alice Example",
	}, DefaultScoreOptions())
	if candidate.Status == domain.MatchAutomatic || candidate.Score >= 95 ||
		candidate.Status != domain.MatchReview {
		t.Fatalf("no-code candidate = %#v", candidate)
	}
}

func TestCollectionDownweightUsesBodyAndAttachment(t *testing.T) {
	cases := []struct {
		name     string
		resource domain.Resource
	}{
		{
			name: "body",
			resource: domain.Resource{
				Name:     "release pack",
				BodyText: "EBWH-361 多部合集",
			},
		},
		{
			name: "attachment",
			resource: domain.Resource{
				Name:       "release pack",
				Attachment: "EBWH-361 Complete Collection.torrent",
			},
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			candidate := ScoreCandidate(testMovie(), testCase.resource, DefaultScoreOptions())
			if candidate.Score >= 70 || candidate.Status != domain.MatchRejected || candidate.Reason != "collection_downweight" {
				t.Fatalf("collection candidate = %#v", candidate)
			}
		})
	}
}

func TestCollectionEnglishTermsRequireWordBoundaries(t *testing.T) {
	notCollection := ScoreCandidate(testMovie(), domain.Resource{
		Name: "[EBWH-361] Incomplete recollection story",
	}, DefaultScoreOptions())
	if notCollection.Score != 100 || notCollection.Status != domain.MatchAutomatic || notCollection.Reason != "exact_code_title" {
		t.Fatalf("substring incorrectly treated as a collection: %#v", notCollection)
	}

	for _, title := range []string{
		"[EBWH-361] Complete best of release",
		"[EBWH-361] Studio Anthology",
	} {
		candidate := ScoreCandidate(testMovie(), domain.Resource{Name: title}, DefaultScoreOptions())
		if candidate.Reason != "collection_downweight" || candidate.Status != domain.MatchRejected {
			t.Fatalf("%q was not downweighted: %#v", title, candidate)
		}
	}
}

func TestMetadataDateVariantsAreBoundsSafe(t *testing.T) {
	movie := testMovie()
	movie.Title = "Beautiful Teacher Story"
	resource := domain.Resource{Name: movie.Title}

	valid := ScoreCandidate(movie, domain.Resource{
		Name:     movie.Title,
		BodyText: "released 09/11/2026",
	}, DefaultScoreOptions())
	if valid.Score != 94 || valid.Reason != "fuzzy_title_metadata" {
		t.Fatalf("valid date metadata = %#v", valid)
	}

	for _, releaseDate := range []string{"2026-09", "2026-09-", "2026", "not-a-date"} {
		t.Run(releaseDate, func(t *testing.T) {
			movie.ReleaseDate = releaseDate
			candidate := ScoreCandidate(movie, resource, DefaultScoreOptions())
			if candidate.Status != domain.MatchRejected || candidate.Reason != "fuzzy_title_only" {
				t.Fatalf("malformed date candidate = %#v", candidate)
			}
		})
	}

	movie.ReleaseDate = "2026-09-11T06:02:03+08:00"
	validRFC3339 := ScoreCandidate(movie, domain.Resource{
		Name:     movie.Title,
		BodyText: "released 09/11/2026",
	}, DefaultScoreOptions())
	if validRFC3339.Score != 94 || validRFC3339.Reason != "fuzzy_title_metadata" {
		t.Fatalf("RFC3339 date metadata = %#v", validRFC3339)
	}
}

func TestScoreAllDeduplicatesInfohash(t *testing.T) {
	resources := []domain.Resource{
		{SourceID: "sehuatang", AssetType: "magnet", Name: "[EBWH-361] first", Infohash: "aabb"},
		{SourceID: "sehuatang", AssetType: "magnet", Name: "[EBWH-361] duplicate", Infohash: "AABB"},
	}
	candidates := ScoreAll(testMovie(), resources, DefaultScoreOptions())
	if len(candidates) != 1 {
		t.Fatalf("candidates = %#v", candidates)
	}
}

func TestScoreAllDeduplicatesED2KHash(t *testing.T) {
	resources := []domain.Resource{
		{SourceID: "agaghhh", AssetType: "ed2k", Name: "[EBWH-361] first", ED2KHash: " aabbccddeeff "},
		{SourceID: "agaghhh", AssetType: "ed2k", Name: "[EBWH-361] duplicate", ED2KHash: "AABBCCDDEEFF"},
	}
	candidates := ScoreAll(testMovie(), resources, DefaultScoreOptions())
	if len(candidates) != 1 {
		t.Fatalf("candidates = %#v", candidates)
	}
	if candidates[0].Resource.Name != "[EBWH-361] first" {
		t.Fatalf("dedupe kept %#v", candidates[0].Resource)
	}
}

func TestScoreAllKeepsBestDuplicateHash(t *testing.T) {
	resources := []domain.Resource{
		{
			SourceID: "sehuatang", AssetType: "magnet", Name: "[EBWH-361] Complete Collection",
			Infohash: "AABBCCDDEEFF",
		},
		{
			SourceID: "sehuatang", AssetType: "magnet", Name: "[EBWH-361] exact release",
			Infohash: " aabbccddeeff ",
		},
	}
	candidates := ScoreAll(testMovie(), resources, DefaultScoreOptions())
	if len(candidates) != 1 {
		t.Fatalf("candidates = %#v", candidates)
	}
	if candidates[0].Score != 100 || candidates[0].Reason != "exact_code_title" || candidates[0].Status != domain.MatchAutomatic {
		t.Fatalf("dedupe did not keep the higher-scoring resource: %#v", candidates[0])
	}
}

func TestScoreAllDeduplicatesAcrossHashFields(t *testing.T) {
	resources := []domain.Resource{
		{
			SourceID: "sehuatang", AssetType: "magnet", Name: "[EBWH-361] Complete Collection",
			Infohash: "AABBCCDDEEFF", ED2KHash: "001122334455",
		},
		{
			SourceID: "agaghhh", AssetType: "ed2k", Name: "[EBWH-361] exact release",
			Infohash: "112233445566", ED2KHash: " 001122334455 ",
		},
		{
			SourceID: "agaghhh", AssetType: "ed2k", Name: "[EBWH-361] transitive duplicate",
			ED2KHash: "001122334455",
		},
	}
	candidates := ScoreAll(testMovie(), resources, DefaultScoreOptions())
	if len(candidates) != 1 {
		t.Fatalf("cross-field duplicates were not merged: %#v", candidates)
	}
	if candidates[0].Score != 100 || candidates[0].Reason != "exact_code_title" ||
		candidates[0].Resource.Name != "[EBWH-361] exact release" {
		t.Fatalf("dedupe did not keep the best cross-field candidate: %#v", candidates[0])
	}
}

func TestScoreAllTieBreakUsesPublishedTimeThenResourceID(t *testing.T) {
	resources := []domain.Resource{
		{ID: "resource-b", Name: "[EBWH-361] older", PublishedAt: "2026-01-01 00:00:00", Infohash: "aaaa"},
		{ID: "resource-c", Name: "[EBWH-361] newer-b", PublishedAt: "2026-01-02 00:00:00", Infohash: "bbbb"},
		{ID: "resource-a", Name: "[EBWH-361] newer-a", PublishedAt: "2026-01-02 00:00:00", Infohash: "cccc"},
	}
	candidates := ScoreAll(testMovie(), resources, DefaultScoreOptions())
	if len(candidates) != 3 {
		t.Fatalf("candidates = %#v", candidates)
	}
	if candidates[0].Resource.ID != "resource-a" || candidates[1].Resource.ID != "resource-c" || candidates[2].Resource.ID != "resource-b" {
		t.Fatalf("tie order = %#v", candidates)
	}
}
