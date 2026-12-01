package delivery

import (
	"strings"
	"testing"
)

func TestAuditB2RemotePathDefaultsAndRejectsUnsafeComponents(t *testing.T) {
	got, err := RemotePath("", "2026-09-11", "EBWH-361")
	if err != nil {
		t.Fatal(err)
	}
	if got != "/AV/2026/EBWH-361" {
		t.Fatalf("default RemotePath() = %q", got)
	}
	if DefaultRemoteRoot != "/AV" {
		t.Fatalf("DefaultRemoteRoot = %q, want /AV", DefaultRemoteRoot)
	}

	invalidRoots := []string{"//AV", "/AV//remote", "/AV/./remote", "/AV/../remote", `C:\AV`}
	for _, root := range invalidRoots {
		if got, err := RemotePath(root, "2026-09-11", "EBWH-361"); err == nil {
			t.Fatalf("RemotePath root %q was accepted as %q", root, got)
		}
	}

	invalidCodes := []string{"", " ", ".", "..", "../EBWH-361", "EBWH/361", `EBWH\361`, "/EBWH-361"}
	for _, code := range invalidCodes {
		if got, err := RemotePath("/AV", "2026-09-11", code); err == nil {
			t.Fatalf("RemotePath code %q was accepted as %q", code, got)
		}
	}

	got, err = RemotePath("/AV/", "1800-01-01", "SAFE_CODE-1.2")
	if err != nil {
		t.Fatal(err)
	}
	if got != "/AV/undated/SAFE_CODE-1.2" {
		t.Fatalf("normalized trailing-slash root result = %q", got)
	}
}

func TestAuditB2MapRemotePathUsesBoundariesAndLongestPrefix(t *testing.T) {
	mappings := []PathMapping{
		{RemotePrefix: "/AV", LocalPrefix: "/local/av"},
		{RemotePrefix: "/AV/2026", LocalPrefix: "/local/2026"},
		{RemotePrefix: "/AV2", LocalPrefix: "/local/av2"},
	}
	cases := map[string]string{
		"/AV2/EBWH-361":      "/local/av2/EBWH-361",
		"/AV/2026/EBWH-361":  "/local/2026/EBWH-361",
		"/AV/20260/EBWH-361": "/local/av/20260/EBWH-361",
		"/AV/2027/EBWH-361":  "/local/av/2027/EBWH-361",
		"/AV/2026":           "/local/2026",
		"/AV/2026/":          "/local/2026",
	}
	for remote, want := range cases {
		got, err := MapRemotePath(remote, mappings)
		if err != nil {
			t.Fatalf("MapRemotePath(%q): %v", remote, err)
		}
		if got != want {
			t.Fatalf("MapRemotePath(%q) = %q, want %q", remote, got, want)
		}
	}

	if got, err := MapRemotePath("/AV/2026/EBWH-361", []PathMapping{
		{RemotePrefix: "/AV", LocalPrefix: "/local/av"},
		{RemotePrefix: "/AV2", LocalPrefix: "/local/av2"},
	}); err != nil || got != "/local/av/2026/EBWH-361" {
		t.Fatalf("path-boundary match = %q err=%v", got, err)
	}
}

func TestAuditB2MapRemotePathFailsClosedOnInvalidOrAmbiguousMappings(t *testing.T) {
	invalid := []struct {
		remote   string
		mappings []PathMapping
	}{
		{remote: "//AV/2026/EBWH-361", mappings: []PathMapping{{RemotePrefix: "/AV", LocalPrefix: "/local/av"}}},
		{remote: "/AV//2026/EBWH-361", mappings: []PathMapping{{RemotePrefix: "/AV", LocalPrefix: "/local/av"}}},
		{remote: "/AV/2026/EBWH-361", mappings: []PathMapping{{RemotePrefix: "AV", LocalPrefix: "/local/av"}}},
		{remote: "/AV/2026/EBWH-361", mappings: []PathMapping{{RemotePrefix: "/AV//2026", LocalPrefix: "/local/av"}}},
		{remote: "/AV/2026/EBWH-361", mappings: []PathMapping{{RemotePrefix: "/AV", LocalPrefix: "/local//av"}}},
	}
	for index, tc := range invalid {
		if got, err := MapRemotePath(tc.remote, tc.mappings); err == nil {
			t.Fatalf("invalid case %d was accepted as %q", index, got)
		}
	}

	ambiguous := []PathMapping{
		{RemotePrefix: "/AV", LocalPrefix: "/local/first"},
		{RemotePrefix: "/AV/", LocalPrefix: "/local/second"},
	}
	got, err := MapRemotePath("/AV/2026/EBWH-361", ambiguous)
	if err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("ambiguous mapping result = %q err=%v", got, err)
	}

	identical := []PathMapping{
		{RemotePrefix: "/AV", LocalPrefix: "/local/av"},
		{RemotePrefix: "/AV/", LocalPrefix: "/local/av/"},
	}
	got, err = MapRemotePath("/AV/2026/EBWH-361", identical)
	if err != nil || got != "/local/av/2026/EBWH-361" {
		t.Fatalf("identical duplicate result = %q err=%v", got, err)
	}
}
