package api

import "testing"

// TestCSVResourceImportSizeBoundary keeps the unified endpoint's CSV ceiling at
// the legacy dedicated-upload bound. The check is exercised as a pure size
// predicate so the boundary can be verified without staging a 512 MiB file.
func TestCSVResourceImportSizeBoundary(t *testing.T) {
	if resourceImportMaxUpload <= legacyCSVUploadMaxBytes {
		t.Fatalf("unified import ceiling %d no longer exceeds the legacy CSV ceiling %d",
			resourceImportMaxUpload, legacyCSVUploadMaxBytes)
	}
	cases := []struct {
		name     string
		size     int64
		tooLarge bool
	}{
		{name: "empty", size: 0, tooLarge: false},
		{name: "one byte", size: 1, tooLarge: false},
		{name: "just below legacy ceiling", size: legacyCSVUploadMaxBytes - 1, tooLarge: false},
		{name: "exactly legacy ceiling", size: legacyCSVUploadMaxBytes, tooLarge: false},
		{name: "one byte over legacy ceiling", size: legacyCSVUploadMaxBytes + 1, tooLarge: true},
		{name: "unified ceiling", size: resourceImportMaxUpload, tooLarge: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := csvResourceImportTooLarge(testCase.size); got != testCase.tooLarge {
				t.Fatalf("csvResourceImportTooLarge(%d) = %v, want %v", testCase.size, got, testCase.tooLarge)
			}
		})
	}
}
