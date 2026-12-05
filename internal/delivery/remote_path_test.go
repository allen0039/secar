package delivery

import (
	"strings"
	"testing"
)

func TestRemotePathDefaultsAndYear(t *testing.T) {
	cases := []struct {
		name        string
		root        string
		releaseDate string
		code        string
		want        string
	}{
		{"default root", "", "2026-09-11", "EBWH-361", "/AV/2026/EBWH-361"},
		{"configured root", "/mnt/remote/", "2026-09-11", "EBWH-361", "/mnt/remote/2026/EBWH-361"},
		{"year only", "/AV", "2026", "EBWH-361", "/AV/2026/EBWH-361"},
		{"undated", "/AV", "", "EBWH-361", "/AV/undated/EBWH-361"},
		{"invalid date", "/AV", "not-a-date", "EBWH-361", "/AV/undated/EBWH-361"},
		{"out of range", "/AV", "1800-01-01", "EBWH-361", "/AV/undated/EBWH-361"},
		{"allowed punctuation", "/AV", "2026-01-01", "ABC_123.45-X", "/AV/2026/ABC_123.45-X"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := RemotePath(tc.root, tc.releaseDate, tc.code)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("RemotePath() = %q, want %q", got, tc.want)
			}
			if !strings.HasPrefix(got, "/") || strings.Contains(got, "..") {
				t.Fatalf("remote path is not clean and absolute: %q", got)
			}
		})
	}
}

func TestRemotePathRejectsUnsafeInputs(t *testing.T) {
	cases := []struct {
		name string
		root string
		code string
	}{
		{"relative root", "AV", "EBWH-361"},
		{"relative traversal root", "../AV", "EBWH-361"},
		{"double leading slash root", "//AV", "EBWH-361"},
		{"empty root component", "/AV//remote", "EBWH-361"},
		{"dot root component", "/AV/./remote", "EBWH-361"},
		{"traversal root component", "/AV/../remote", "EBWH-361"},
		{"backslash root", `C:\AV`, "EBWH-361"},
		{"control root", "/AV/\x00remote", "EBWH-361"},
		{"empty code", "/AV", ""},
		{"blank code", "/AV", "   "},
		{"code slash", "/AV", "EBWH/361"},
		{"absolute code", "/AV", "/EBWH-361"},
		{"code backslash", "/AV", `EBWH\361`},
		{"code traversal", "/AV", "../EBWH-361"},
		{"code embedded traversal", "/AV", "EBWH..361"},
		{"code dot", "/AV", "."},
		{"code double dot", "/AV", ".."},
		{"code space", "/AV", "EBWH 361"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := RemotePath(tc.root, "2026-01-01", tc.code); err == nil {
				t.Fatalf("RemotePath accepted unsafe input: %q", got)
			}
		})
	}
}

func TestMapRemotePathUsesBoundariesAndLongestPrefix(t *testing.T) {
	mappings := []PathMapping{
		{RemotePrefix: "/AV", LocalPrefix: "/local/av"},
		{RemotePrefix: "/AV/2026", LocalPrefix: "/local/year-2026"},
		{RemotePrefix: "/AV2", LocalPrefix: "/local/av2"},
	}
	cases := map[string]string{
		"/AV2/2026/EBWH-361": "/local/av2/2026/EBWH-361",
		"/AV/2026/EBWH-361":  "/local/year-2026/EBWH-361",
		"/AV/2027/EBWH-361":  "/local/av/2027/EBWH-361",
		"/AV":                "/local/av",
		"/AV/2026":           "/local/year-2026",
	}
	for remote, want := range cases {
		t.Run(remote, func(t *testing.T) {
			got, err := MapRemotePath(remote, mappings)
			if err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Fatalf("MapRemotePath(%q) = %q, want %q", remote, got, want)
			}
		})
	}
}

func TestMapRemotePathRejectsInvalidInputs(t *testing.T) {
	validMappings := []PathMapping{{RemotePrefix: "/AV", LocalPrefix: "/local/av"}}
	cases := []struct {
		name       string
		remotePath string
		mappings   []PathMapping
	}{
		{"no mappings", "/AV/2026/EBWH-361", nil},
		{"no match", "/MEDIA/2026/EBWH-361", validMappings},
		{"relative remote", "AV/2026/EBWH-361", validMappings},
		{"remote empty component", "/AV//2026/EBWH-361", validMappings},
		{"double leading remote slash", "//AV/2026/EBWH-361", validMappings},
		{"remote traversal", "/AV/2026/../EBWH-361", validMappings},
		{"remote backslash", `/AV/2026/EBWH-361\`, validMappings},
		{
			"relative remote prefix",
			"/AV/2026/EBWH-361",
			[]PathMapping{{RemotePrefix: "AV", LocalPrefix: "/local/av"}},
		},
		{
			"relative local prefix",
			"/AV/2026/EBWH-361",
			[]PathMapping{{RemotePrefix: "/AV", LocalPrefix: "local/av"}},
		},
		{
			"remote prefix empty component",
			"/AV/2026/EBWH-361",
			[]PathMapping{{RemotePrefix: "/AV//2026", LocalPrefix: "/local/av"}},
		},
		{
			"local prefix empty component",
			"/AV/2026/EBWH-361",
			[]PathMapping{{RemotePrefix: "/AV", LocalPrefix: "/local//av"}},
		},
		{
			"local traversal",
			"/AV/2026/EBWH-361",
			[]PathMapping{{RemotePrefix: "/AV", LocalPrefix: "/local/../av"}},
		},
		{
			"root mapping cannot match unrelated prefix",
			"/AV2/2026/EBWH-361",
			[]PathMapping{{RemotePrefix: "/AV", LocalPrefix: "/local/av"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := MapRemotePath(tc.remotePath, tc.mappings); err == nil {
				t.Fatalf("MapRemotePath accepted invalid input: %q", got)
			}
		})
	}
}

func TestMapRemotePathRejectsAmbiguousRemotePrefix(t *testing.T) {
	mappings := []PathMapping{
		{RemotePrefix: "/AV", LocalPrefix: "/local/first"},
		{RemotePrefix: "/AV/", LocalPrefix: "/local/second"},
	}
	got, err := MapRemotePath("/AV/2026/EBWH-361", mappings)
	if err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("ambiguous mapping result = %q err = %v", got, err)
	}
}

func TestMapRemotePathAcceptsIdenticalDuplicateMapping(t *testing.T) {
	mappings := []PathMapping{
		{RemotePrefix: "/AV", LocalPrefix: "/local/av"},
		{RemotePrefix: "/AV/", LocalPrefix: "/local/av/"},
	}
	got, err := MapRemotePath("/AV/2026/EBWH-361", mappings)
	if err != nil {
		t.Fatal(err)
	}
	if got != "/local/av/2026/EBWH-361" {
		t.Fatalf("identical duplicate mapping result = %q", got)
	}
}

func TestTierFolderSegmentAndVersionedPaths(t *testing.T) {
	cases := map[int]string{
		1: "v1_base", 2: "v2_zh_sub", 3: "v3_uncensored", 4: "v4_uncensored_zh_sub",
		0: "v0_unknown", 9: "v0_unknown",
	}
	for tier, want := range cases {
		if got := TierFolderSegment(tier); got != want {
			t.Fatalf("TierFolderSegment(%d) = %q, want %q", tier, got, want)
		}
	}
	got, err := VersionedCD2Path("/AV/2026/SSIS-123", 2, "")
	if err != nil || got != "/AV/2026/SSIS-123/v2_zh_sub" {
		t.Fatalf("VersionedCD2Path = %q err=%v", got, err)
	}
	suffixed, err := VersionedCD2Path("/AV/2026/SSIS-123", 3, "AB-12!")
	if err != nil || suffixed != "/AV/2026/SSIS-123/v3_uncensored_ab12" {
		t.Fatalf("suffixed VersionedCD2Path = %q err=%v", suffixed, err)
	}
	for _, unsafe := range []string{"", "/AV/../etc", "relative/path"} {
		if _, err := VersionedCD2Path(unsafe, 1, ""); err == nil {
			t.Fatalf("VersionedCD2Path(%q) should fail", unsafe)
		}
	}
	if got := VersionedQBPath("/downloads/2026/SSIS-123", 4, ""); got != "/downloads/2026/SSIS-123/v4_uncensored_zh_sub" {
		t.Fatalf("VersionedQBPath = %q", got)
	}
	if got := VersionedQBPath("/downloads/2026/SSIS-123", 2, "Token-9"); got != "/downloads/2026/SSIS-123/v2_zh_sub_token9" {
		t.Fatalf("suffixed VersionedQBPath = %q", got)
	}
	if got := VersionedQBPath("", 1, ""); got != "/v1_base" {
		t.Fatalf("empty VersionedQBPath = %q", got)
	}
	if got := TierFolderSegmentSuffix(3, "AB-12!"); got != "v3_uncensored_ab12" {
		t.Fatalf("TierFolderSegmentSuffix = %q", got)
	}
}

func TestIsSafeVersionedCD2Path(t *testing.T) {
	cases := []struct {
		name string
		path string
		root string
		want bool
	}{
		{"isolated child", "/AV/2026/SSIS-123/v1_base", "/AV", true},
		{"suffixed child", "/AV/2026/SSIS-123/v2_zh_sub_ab12", "/AV", true},
		{"unknown tier", "/AV/2026/SSIS-123/v0_unknown", "/AV", true},
		{"root itself", "/AV", "/AV", false},
		{"outside root", "/other/2026/SSIS-123/v1_base", "/AV", false},
		{"shared parent", "/AV/2026/SSIS-123", "/AV", false},
		{"non-versioned child", "/AV/2026/SSIS-123/video", "/AV", false},
		{"traversal", "/AV/2026/SSIS-123/../v1_base", "/AV", false},
		{"relative", "AV/2026/SSIS-123/v1_base", "/AV", false},
		{"empty root", "/AV/2026/SSIS-123/v1_base", "", false},
		{"root slash allows deep child", "/115open/云下载/v1_base", "/", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsSafeVersionedCD2Path(tc.path, tc.root); got != tc.want {
				t.Fatalf("IsSafeVersionedCD2Path(%q, %q) = %v, want %v", tc.path, tc.root, got, tc.want)
			}
		})
	}
}
