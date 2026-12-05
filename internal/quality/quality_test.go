package quality

import (
	"testing"

	"mgb-light/internal/domain"
)

func TestTierLadderParsingAndLabels(t *testing.T) {
	cases := []struct {
		value string
		tier  Tier
		slug  string
		label string
	}{
		{"base", TierBase, "base", "普通版"},
		{"2", TierZhSub, "zh_sub", "中文字幕"},
		{"uncensored", TierUncensored, "uncensored", "无码破解"},
		{"4", TierUncensoredZhSub, "uncensored_zh_sub", "无码破解+中字"},
		{"unknown", TierUnknown, "unknown", "未识别"},
	}
	for _, tc := range cases {
		if got := ParseTier(tc.value); got != tc.tier {
			t.Fatalf("ParseTier(%q) = %v, want %v", tc.value, got, tc.tier)
		}
		if got := tc.tier.String(); got != tc.slug {
			t.Fatalf("Tier(%d).String() = %q, want %q", tc.tier, got, tc.slug)
		}
		if got := TierLabel(tc.tier); got != tc.label {
			t.Fatalf("TierLabel(%d) = %q, want %q", tc.tier, got, tc.label)
		}
	}
}

func TestClassifyResourceCombinesSignals(t *testing.T) {
	cases := []struct {
		name       string
		movie      domain.Movie
		resource   domain.Resource
		tier       Tier
		zhSub      bool
		uncensored bool
		resolution string
	}{
		{
			name:     "plain 1080p stays base",
			resource: domain.Resource{Name: "ABC-123 1080p.mp4"},
			tier:     TierBase, resolution: "1080p",
		},
		{
			name:     "4K never raises tier",
			resource: domain.Resource{Name: "ABC-123 2160p.mkv"},
			tier:     TierBase, resolution: "4K",
		},
		{
			name:     "-C suffix means chinese subtitles",
			resource: domain.Resource{Name: "ABC-123-C.mp4"},
			tier:     TierZhSub, zhSub: true,
		},
		{
			name:     "-UC suffix means uncensored with subtitles",
			resource: domain.Resource{Name: "ABC-123-UC.mp4"},
			tier:     TierUncensoredZhSub, zhSub: true, uncensored: true,
		},
		{
			name:     "-U suffix means uncensored",
			resource: domain.Resource{Name: "ABC-123-U.mp4"},
			tier:     TierUncensored, uncensored: true,
		},
		{
			name:     "body keyword detects uncensored",
			resource: domain.Resource{Name: "ABC-123", BodyText: "无码破解流出"},
			tier:     TierUncensored, uncensored: true,
		},
		{
			name:     "explicit chinese subtitle field",
			resource: domain.Resource{Name: "ABC-123", Subtitles: []string{"简体中文"}},
			tier:     TierZhSub, zhSub: true,
		},
		{
			name:     "forum 103 is a chinese subtitle board",
			resource: domain.Resource{Name: "ABC-123", Metadata: map[string]any{"import": map[string]any{"forum_id": "103"}}},
			tier:     TierZhSub, zhSub: true,
		},
		{
			name:     "forum 38 is an uncensored board",
			resource: domain.Resource{Name: "ABC-123", Metadata: map[string]any{"import": map[string]any{"forum_id": 38}}},
			tier:     TierUncensored, uncensored: true,
		},
		{
			name:     "strm marker",
			resource: domain.Resource{Name: "ABC-123.strm"},
			tier:     TierBase,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			profile := ClassifyResource(tc.movie, tc.resource)
			if profile.Tier != tc.tier {
				t.Fatalf("tier = %v (%s), want %v", profile.Tier, profile.Tier, tc.tier)
			}
			if profile.HasZhSub != tc.zhSub {
				t.Fatalf("hasZhSub = %v, want %v", profile.HasZhSub, tc.zhSub)
			}
			if profile.IsUncensored != tc.uncensored {
				t.Fatalf("isUncensored = %v, want %v", profile.IsUncensored, tc.uncensored)
			}
			if tc.resolution != "" && profile.Resolution != tc.resolution {
				t.Fatalf("resolution = %q, want %q", profile.Resolution, tc.resolution)
			}
		})
	}
}

func TestClassifyEmbyItemUsesStreamsPathsAndTags(t *testing.T) {
	item := domain.EmbyItem{
		Name: "ABC-123",
		Path: "/media/movies/ABC-123/ABC-123.mkv",
		MediaSources: []domain.EmbyMediaSource{{
			Path: "/media/movies/ABC-123/ABC-123.mkv",
			MediaStreams: []domain.EmbyMediaStream{
				{Type: "Video", Height: 2160},
				{Type: "Subtitle", Language: "chi"},
			},
		}},
		Tags: []string{"无码"},
	}
	profile := ClassifyEmbyItem(item)
	if profile.Tier != TierUncensoredZhSub {
		t.Fatalf("tier = %v, want uncensored+zh_sub", profile.Tier)
	}
	if profile.Resolution != "4K" {
		t.Fatalf("resolution = %q, want 4K", profile.Resolution)
	}
	if !profile.HasZhSub || !profile.IsUncensored {
		t.Fatalf("profile = %#v", profile)
	}
}

func TestClassifyEmbyItemDetectsStrmWithoutRaisingTier(t *testing.T) {
	item := domain.EmbyItem{
		Name: "ABC-123",
		Path: "/media/movies/ABC-123/ABC-123.strm",
	}
	profile := ClassifyEmbyItem(item)
	if !profile.IsStrm {
		t.Fatal(".strm path was not detected")
	}
	if profile.Tier != TierBase {
		t.Fatalf("tier = %v, want base", profile.Tier)
	}
}

func TestClassifyEmbyItemReadsVersionIsolationFolders(t *testing.T) {
	cases := []struct {
		path       string
		tier       Tier
		zhSub      bool
		uncensored bool
	}{
		{"/media/ABC-123/v1_base/ABC-123.strm", TierBase, false, false},
		{"/media/ABC-123/v2_zh_sub/ABC-123.strm", TierZhSub, true, false},
		{"/media/ABC-123/v2_zh_sub_ab12cd34/ABC-123.strm", TierZhSub, true, false},
		{"/media/ABC-123/v3_uncensored/ABC-123.strm", TierUncensored, false, true},
		{"/media/ABC-123/v4_uncensored_zh_sub/ABC-123.strm", TierUncensoredZhSub, true, true},
		{"/media/ABC-123/v4_uncensored_zh_sub_ab12cd34/ABC-123.strm", TierUncensoredZhSub, true, true},
	}
	for _, tc := range cases {
		profile := ClassifyEmbyItem(domain.EmbyItem{Name: "ABC-123", Path: tc.path})
		if profile.Tier != tc.tier || profile.HasZhSub != tc.zhSub || profile.IsUncensored != tc.uncensored {
			t.Fatalf("%q profile = %#v, want tier=%v zh=%v uncensored=%v",
				tc.path, profile, tc.tier, tc.zhSub, tc.uncensored)
		}
	}
}
