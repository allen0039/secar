package domain

import "time"

// ImportRow is one fully resolved CSV row ready for persistence: an optional
// movie, the forum post that carried it, and every resource found in it.
type ImportRow struct {
	Post      ContentPost
	Movie     *Movie
	Resources []Resource
	RowNumber int
	// Degraded marks a row that was imported but needs review: a foreign
	// magnet, a shared infohash, or a collection without a code.
	Degraded string
	// RetainPostOnly asks the import transaction to create this post only when
	// it does not exist. A retained post from a record with unusable links must
	// never overwrite a complete post, its metadata, or its original import-job
	// attribution.
	RetainPostOnly bool
}

// ImportRowResult reports what happened to a single row so the caller can build
// a per-row report without a second query.
type ImportRowResult struct {
	PostID           string   `json:"post_id,omitempty"`
	MovieID          string   `json:"movie_id,omitempty"`
	ResourceIDs      []string `json:"resource_ids,omitempty"`
	PostCreated      bool     `json:"post_created"`
	MovieCreated     bool     `json:"movie_created"`
	ResourcesCreated int      `json:"resources_created"`
	ResourcesSkipped int      `json:"resources_skipped"`
	Skipped          int      `json:"skipped"`
	Reason           string   `json:"reason,omitempty"`
}

// ImportBatchResult aggregates one Apply call.
type ImportBatchResult struct {
	PostsCreated     int               `json:"posts_created"`
	PostsUpdated     int               `json:"posts_updated"`
	MoviesCreated    int               `json:"movies_created"`
	MoviesUpdated    int               `json:"movies_updated"`
	ResourcesCreated int               `json:"resources_created"`
	ResourcesSkipped int               `json:"resources_skipped"`
	Rows             []ImportRowResult `json:"rows,omitempty"`
}

// MaxImportAnomalySamples bounds the per-job row-number diagnostics. A file can
// contain thousands of unusable records; the count stays exact while only this
// many logical row numbers (first data record is 1) are retained.
const MaxImportAnomalySamples = 20

// ImportStats is the job-level report. Skipped and Degraded are counters keyed
// by reason so an operator can tell "already imported" apart from "bad data".
type ImportStats struct {
	RowsAnalyzed     int   `json:"rows_analyzed"`
	RowsTotal        int   `json:"rows_total"`
	LinksTotal       int   `json:"links_total"`
	MagnetLinks      int   `json:"magnet_links"`
	ED2KLinks        int   `json:"ed2k_links"`
	DistinctInfohash int   `json:"distinct_infohash"`
	DistinctED2K     int   `json:"distinct_ed2k"`
	PostsCreated     int   `json:"posts_created"`
	PostsUpdated     int   `json:"posts_updated"`
	MoviesCreated    int   `json:"movies_created"`
	MoviesUpdated    int   `json:"movies_updated"`
	ResourcesCreated int   `json:"resources_created"`
	ResourcesSkipped int   `json:"resources_skipped"`
	SizeBytesTotal   int64 `json:"size_bytes_total"`
	// ImportableRows counts records that can persist at least something: a
	// usable link, or a Sehuatang post retained without one. It is deliberately
	// not persisted; it exists so a run with nothing to import cannot look like
	// an ordinary success.
	ImportableRows int `json:"importable_rows,omitempty"`
	// AnomalyRows is a bounded sample of logical row numbers that were rejected
	// as record-level data anomalies (currently no usable magnet/ED2K). The
	// exact count lives in Skipped["no_usable_links"]; row numbers are stored in
	// import_items and reloaded from there for persisted jobs.
	AnomalyRows []int          `json:"anomaly_rows,omitempty"`
	Skipped     map[string]int `json:"skipped"`
	Degraded    map[string]int `json:"degraded"`
}

// ImportJob is the persisted status of one import run.
type ImportJob struct {
	ID             string      `json:"id"`
	Kind           string      `json:"kind"`
	FileName       string      `json:"file_name"`
	Status         string      `json:"status"`
	TracksPoolData bool        `json:"tracks_pool_data"`
	Stats          ImportStats `json:"stats"`
	Error          string      `json:"error,omitempty"`
	StartedAt      time.Time   `json:"started_at"`
	FinishedAt     *time.Time  `json:"finished_at,omitempty"`
}

// ImportItem records a non-trivial per-row outcome. Created rows are not
// persisted row by row to keep 150k-row imports cheap.
type ImportItem struct {
	RowNumber  int    `json:"row_number"`
	Outcome    string `json:"outcome"`
	Reason     string `json:"reason,omitempty"`
	MovieID    string `json:"movie_id,omitempty"`
	ResourceID string `json:"resource_id,omitempty"`
	ExternalID string `json:"external_id,omitempty"`
}
