package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
)

type Performer struct {
	Name   string `json:"name"`
	Gender string `json:"gender,omitempty"`
}

type Movie struct {
	ID              string         `json:"id"`
	ExternalID      string         `json:"external_id,omitempty"`
	SourceID        string         `json:"source_id,omitempty"`
	URL             string         `json:"url,omitempty"`
	NormalizedCode  string         `json:"normalized_code"`
	Title           string         `json:"title"`
	Description     string         `json:"description,omitempty"`
	ReleaseDate     string         `json:"release_date,omitempty"`
	DurationMinutes int            `json:"duration_minutes,omitempty"`
	Rating          float64        `json:"rating,omitempty"`
	RatingCount     int            `json:"rating_count,omitempty"`
	CoverURL        string         `json:"cover_url,omitempty"`
	Maker           string         `json:"maker,omitempty"`
	Publisher       string         `json:"publisher,omitempty"`
	Series          string         `json:"series,omitempty"`
	Directors       []string       `json:"directors,omitempty"`
	Performers      []Performer    `json:"performers,omitempty"`
	Tags            []string       `json:"tags,omitempty"`
	ParseWarnings   []string       `json:"parse_warnings,omitempty"`
	Metadata        map[string]any `json:"metadata,omitempty"`
	CreatedAt       time.Time      `json:"created_at,omitempty"`
	UpdatedAt       time.Time      `json:"updated_at,omitempty"`
}

// CoverCandidate is one original cover URL recorded for a movie. The URL is
// kept server-side only: the console always receives the same-origin proxy
// path, never the upstream address. Source keeps the provider identity
// (avfan, javdb, sehuatang, x1080, momo, screenshot, unknown) so automatic
// precedence and the source label stay traceable.
type CoverCandidate struct {
	ID         string    `json:"id"`
	MovieID    string    `json:"-"`
	Source     string    `json:"source"`
	URL        string    `json:"-"`
	Referer    string    `json:"-"`
	Width      int       `json:"width,omitempty"`
	Height     int       `json:"height,omitempty"`
	Origin     string    `json:"origin,omitempty"`
	ManualOnly bool      `json:"manual_only,omitempty"`
	CreatedAt  time.Time `json:"registered_at,omitempty"`
}

// CoverState is the saved selection for a movie. An empty ManualCandidateID
// means automatic precedence is in effect. Version changes on every explicit
// selection so the console can bust its image cache without a second request.
type CoverState struct {
	MovieID           string     `json:"movie_id"`
	ManualCandidateID string     `json:"manual_candidate_id,omitempty"`
	Version           int64      `json:"version"`
	UpdatedAt         time.Time  `json:"updated_at,omitempty"`
	ManualUpdatedAt   *time.Time `json:"manual_updated_at,omitempty"`
}

type RankingEntry struct {
	Rank  int     `json:"rank"`
	Page  int     `json:"page,omitempty"`
	Movie Movie   `json:"movie"`
	Score float64 `json:"score,omitempty"`
}

type Ranking struct {
	ID         string         `json:"id"`
	SourceID   string         `json:"source_id"`
	Kind       string         `json:"kind"`
	CapturedAt time.Time      `json:"captured_at"`
	Page       int            `json:"page"`
	Pages      int            `json:"pages,omitempty"`
	RawHash    string         `json:"raw_hash"`
	Entries    []RankingEntry `json:"entries"`
}

type Resource struct {
	ID          string          `json:"id"`
	SourceID    string          `json:"source_id"`
	PostID      string          `json:"post_id,omitempty"`
	MovieID     string          `json:"movie_id,omitempty"`
	AssetType   string          `json:"asset_type"`
	URI         string          `json:"-"`
	URIHash     string          `json:"uri_hash,omitempty"`
	Infohash    string          `json:"infohash,omitempty"`
	ED2KHash    string          `json:"ed2k_hash,omitempty"`
	TorrentSHA1 string          `json:"torrent_sha1,omitempty"`
	Name        string          `json:"name"`
	SizeBytes   int64           `json:"size_bytes,omitempty"`
	Quality     []string        `json:"quality,omitempty"`
	Subtitles   []string        `json:"subtitles,omitempty"`
	PublishedAt string          `json:"published_at,omitempty"`
	Attachment  string          `json:"attachment_name,omitempty"`
	BodyText    string          `json:"-"`
	Payload     *TorrentPayload `json:"-"`
	Metadata    map[string]any  `json:"metadata,omitempty"`
	CreatedAt   time.Time       `json:"created_at,omitempty"`
}

type TorrentPayload struct {
	FileName string `json:"-"`
	MIMEType string `json:"-"`
	Size     int64  `json:"-"`
	SHA256   string `json:"-"`
	Data     []byte `json:"-"`
}

type ContentPost struct {
	ID            string         `json:"id"`
	SourceID      string         `json:"source_id"`
	ExternalID    string         `json:"external_id"`
	ForumID       string         `json:"forum_id,omitempty"`
	Title         string         `json:"title"`
	URL           string         `json:"url,omitempty"`
	Author        string         `json:"author,omitempty"`
	PublishedAt   string         `json:"published_at,omitempty"`
	Images        []string       `json:"images,omitempty"`
	BodyText      string         `json:"-"`
	ContentHash   string         `json:"content_hash"`
	ParseWarnings []string       `json:"parse_warnings,omitempty"`
	Metadata      map[string]any `json:"metadata,omitempty"`
	FetchedAt     time.Time      `json:"fetched_at,omitempty"`
}

type CollectionStats struct {
	Posts          int        `json:"posts"`
	Resources      int        `json:"resources"`
	Movies         int        `json:"movies"`
	ImagePosts     int        `json:"image_posts"`
	LastCapturedAt *time.Time `json:"last_captured_at,omitempty"`
}

type CollectionPlan struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	Enabled         bool       `json:"enabled"`
	SourceID        string     `json:"source_id"`
	ForumID         string     `json:"forum_id"`
	TypeID          string     `json:"type_id"`
	StartPage       int        `json:"start_page"`
	EndPage         int        `json:"end_page"`
	IntervalMinutes int        `json:"interval_minutes"`
	ScheduleType    string     `json:"schedule_type"`
	CronExpression  string     `json:"cron_expression,omitempty"`
	CronTimezone    string     `json:"cron_timezone,omitempty"`
	IncludeKeywords []string   `json:"include_keywords"`
	ExcludeKeywords []string   `json:"exclude_keywords"`
	LastStatus      string     `json:"last_status"`
	LastError       string     `json:"last_error,omitempty"`
	LastPosts       int        `json:"last_posts"`
	LastResources   int        `json:"last_resources"`
	LastRunAt       *time.Time `json:"last_run_at,omitempty"`
	NextRunAt       time.Time  `json:"next_run_at"`
	CreatedAt       time.Time  `json:"created_at,omitempty"`
	UpdatedAt       time.Time  `json:"updated_at,omitempty"`
}

type CollectionPlanRun struct {
	ID         string     `json:"id"`
	PlanID     string     `json:"plan_id"`
	Status     string     `json:"status"`
	ForumID    string     `json:"forum_id,omitempty"`
	TypeID     string     `json:"type_id,omitempty"`
	StartPage  int        `json:"start_page"`
	EndPage    int        `json:"end_page"`
	Posts      int        `json:"posts"`
	Resources  int        `json:"resources"`
	Skipped    int        `json:"skipped"`
	Error      string     `json:"error,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

type DeliveryState string

const (
	DeliveryPending          DeliveryState = "pending"
	DeliverySubmitted        DeliveryState = "submitted"
	DeliveryDownloading      DeliveryState = "downloading"
	DeliveryCompleted        DeliveryState = "completed"
	DeliverySkippedDuplicate DeliveryState = "skipped_duplicate"
	DeliveryFailed           DeliveryState = "failed"
)

type DeliveryJob struct {
	ID          string        `json:"id"`
	MovieID     string        `json:"movie_id"`
	ResourceID  string        `json:"resource_id"`
	TargetID    string        `json:"target_id"`
	SavePath    string        `json:"save_path"`
	DeliveryKey string        `json:"delivery_key"`
	State       DeliveryState `json:"state"`
	RetryRound  int           `json:"retry_round"`
	ExternalID  string        `json:"external_id,omitempty"`
	CreatedAt   time.Time     `json:"created_at,omitempty"`
	UpdatedAt   time.Time     `json:"updated_at,omitempty"`
}

type DeliveryJobView struct {
	DeliveryJob
	AssetType  string `json:"asset_type"`
	Name       string `json:"name"`
	MovieCode  string `json:"movie_code,omitempty"`
	MovieTitle string `json:"movie_title,omitempty"`
}

type MatchStatus string

const (
	MatchAutomatic MatchStatus = "automatic"
	MatchReview    MatchStatus = "review"
	MatchRejected  MatchStatus = "rejected"
)

type Candidate struct {
	Resource Resource    `json:"resource"`
	Score    int         `json:"score"`
	Reason   string      `json:"reason"`
	Status   MatchStatus `json:"status"`
}

type DeliveryCapability struct {
	Target    string `json:"target"`
	AssetType string `json:"asset_type"`
	Supported bool   `json:"supported"`
	Reason    string `json:"reason,omitempty"`
}

type EmbyMediaStream struct {
	Type         string `json:"type,omitempty"`
	Codec        string `json:"codec,omitempty"`
	Language     string `json:"language,omitempty"`
	Title        string `json:"title,omitempty"`
	DisplayTitle string `json:"display_title,omitempty"`
	Width        int    `json:"width,omitempty"`
	Height       int    `json:"height,omitempty"`
	IsExternal   bool   `json:"is_external,omitempty"`
}

type EmbyMediaSource struct {
	ID           string            `json:"id,omitempty"`
	Name         string            `json:"name,omitempty"`
	Path         string            `json:"path,omitempty"`
	Size         int64             `json:"size,omitempty"`
	Container    string            `json:"container,omitempty"`
	MediaStreams []EmbyMediaStream `json:"media_streams,omitempty"`
}

type EmbyItem struct {
	ID                 string            `json:"id"`
	EmbyID             string            `json:"emby_id"`
	Name               string            `json:"name"`
	Path               string            `json:"path,omitempty"`
	Code               string            `json:"code,omitempty"`
	MovieID            string            `json:"movie_id,omitempty"`
	LibraryID          string            `json:"library_id,omitempty"`
	ProviderIDs        map[string]string `json:"provider_ids,omitempty"`
	ProductionYear     int               `json:"production_year,omitempty"`
	PremiereDate       string            `json:"premiere_date,omitempty"`
	DateCreated        string            `json:"date_created,omitempty"`
	MediaSources       []EmbyMediaSource `json:"media_sources,omitempty"`
	Tags               []string          `json:"tags,omitempty"`
	Genres             []string          `json:"genres,omitempty"`
	VersionTier        int               `json:"version_tier,omitempty"`
	VersionProfile     map[string]any    `json:"version_profile,omitempty"`
	IsStrm             bool              `json:"is_strm,omitempty"`
	FileSize           int64             `json:"file_size,omitempty"`
	ContentFingerprint string            `json:"content_fingerprint,omitempty"`
	// ConnectionFingerprint identifies the Emby connection that last observed
	// the item. It is a hash, never the URL or API key, and keeps a new
	// connection from reconciling items it never actually saw.
	ConnectionFingerprint string     `json:"-"`
	Status                string     `json:"status,omitempty"`
	RemovedAt             *time.Time `json:"removed_at,omitempty"`
	RemovalCause          string     `json:"removal_cause,omitempty"`
	LastSyncRunID         string     `json:"last_sync_run_id,omitempty"`
	LastSeenAt            time.Time  `json:"last_seen_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

// EmbyEvent is one entry in the media-library changelog. It records arrivals,
// version changes and removals so the console can show a readable stream and
// Phase 2 can react to library changes.
type EmbyEvent struct {
	ID        string         `json:"id"`
	EmbyID    string         `json:"emby_id,omitempty"`
	MovieID   string         `json:"movie_id,omitempty"`
	Code      string         `json:"code,omitempty"`
	EventType string         `json:"event_type"`
	Source    string         `json:"source,omitempty"`
	Cause     string         `json:"cause,omitempty"`
	Path      string         `json:"path,omitempty"`
	OldTier   int            `json:"old_tier,omitempty"`
	NewTier   int            `json:"new_tier,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
}

type EmbyStats struct {
	Items                int        `json:"items"`
	LinkedMovies         int        `json:"linked_movies"`
	Movies               int        `json:"movies"`
	MoviesWithoutEmby    int        `json:"movies_without_emby"`
	ItemsWithoutMovie    int        `json:"items_without_movie"`
	ItemsWithoutMetadata int        `json:"items_without_metadata"`
	ItemsWithoutCode     int        `json:"items_without_code"`
	CoveragePercent      float64    `json:"coverage_percent"`
	LastSyncAt           *time.Time `json:"last_sync_at,omitempty"`
}

// Upgrade cleanup lifecycle states.
const (
	UpgradeWaitingEmby    = "waiting_emby"
	UpgradePendingConfirm = "pending_confirm"
	UpgradeCleaning       = "cleaning"
	UpgradeCompleted      = "completed"
	UpgradePartialFailed  = "partial_failed"
	UpgradeDismissed      = "dismissed"
	UpgradeFailed         = "failed"
)

// UpgradeCleanup is one Emby closed-loop upgrade job. It records the old and
// new versions of a movie, waits for the new version to be verified inside
// Emby, then drives the three-layer cleanup: CloudDrive2 folder, Emby item and
// the original qBittorrent torrent.
type UpgradeCleanup struct {
	ID                  string   `json:"id"`
	SubscriptionID      string   `json:"subscription_id"`
	SubscriptionItemKey string   `json:"subscription_item_key"`
	MovieID             string   `json:"movie_id"`
	Code                string   `json:"code,omitempty"`
	OldTier             int      `json:"old_tier"`
	NewTier             int      `json:"new_tier"`
	OldResourceID       string   `json:"old_resource_id,omitempty"`
	NewResourceID       string   `json:"new_resource_id,omitempty"`
	OldDeliveryJobID    string   `json:"old_delivery_job_id,omitempty"`
	NewDeliveryJobID    string   `json:"new_delivery_job_id,omitempty"`
	OldEmbyIDs          []string `json:"old_emby_ids,omitempty"`
	NewEmbyIDs          []string `json:"new_emby_ids,omitempty"`
	OldEmbyPaths        []string `json:"old_emby_paths,omitempty"`
	NewEmbyPaths        []string `json:"new_emby_paths,omitempty"`
	OldCD2Path          string   `json:"old_cd2_path,omitempty"`
	NewCD2Path          string   `json:"new_cd2_path,omitempty"`
	// NewPathToken is the delivery-specific path identity recorded when the
	// upgrade was submitted. Verification only accepts destinations whose
	// version folder carries this token; an empty token means the delivery
	// could not supply an identity (push rules, reused job, legacy row) and the
	// old version is kept until a human resolves it.
	NewPathToken string `json:"new_path_token,omitempty"`
	OldQBHash    string `json:"old_qb_hash,omitempty"`
	// ConnectionFingerprint and LibraryIDs are the Emby connection and scope the
	// old-version snapshot was observed on. A cleanup may only be verified or
	// executed while the live connection still matches both; legacy rows with an
	// empty fingerprint are never executed automatically.
	ConnectionFingerprint string         `json:"-"`
	LibraryIDs            []string       `json:"library_ids,omitempty"`
	Mode                  string         `json:"mode"`
	Status                string         `json:"status"`
	CleanupReport         map[string]any `json:"cleanup_report,omitempty"`
	Error                 string         `json:"error,omitempty"`
	CreatedAt             time.Time      `json:"created_at,omitempty"`
	VerifiedAt            *time.Time     `json:"verified_at,omitempty"`
	ExecutedAt            *time.Time     `json:"executed_at,omitempty"`
	UpdatedAt             time.Time      `json:"updated_at,omitempty"`

	// Read-only display enrichment filled by the store.
	MovieTitle       string `json:"movie_title,omitempty"`
	SubscriptionName string `json:"subscription_name,omitempty"`
	OldTierLabel     string `json:"old_tier_label,omitempty"`
	NewTierLabel     string `json:"new_tier_label,omitempty"`
}

// UpgradeCleanupCounts is the per-status badge snapshot for the console queue.
type UpgradeCleanupCounts struct {
	Total          int `json:"total"`
	WaitingEmby    int `json:"waiting_emby"`
	PendingConfirm int `json:"pending_confirm"`
	Cleaning       int `json:"cleaning"`
	Completed      int `json:"completed"`
	PartialFailed  int `json:"partial_failed"`
	Dismissed      int `json:"dismissed"`
	Failed         int `json:"failed"`
}

type WatchEvent struct {
	ID        string         `json:"id"`
	MovieID   string         `json:"movie_id"`
	EventType string         `json:"event_type"`
	Source    string         `json:"source,omitempty"`
	Weight    float64        `json:"weight,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
}

type Recommendation struct {
	Movie   Movie    `json:"movie"`
	Score   float64  `json:"score"`
	Reasons []string `json:"reasons,omitempty"`
	// Reason is the single display line the console renders on a card, for
	// example "和已推送影片同系列". It never mentions delivery history unless a
	// delivery-derived attribute actually matched.
	Reason string `json:"reason,omitempty"`
	// HasDeliverableResource is true only when the local library holds a
	// resource an existing delivery target accepts. It is never guessed from a
	// link.
	HasDeliverableResource bool    `json:"has_deliverable_resource"`
	RankingScore           float64 `json:"ranking_score,omitempty"`
	LastRankedAt           string  `json:"last_ranked_at,omitempty"`
}

type DryRunCandidate struct {
	Source         string             `json:"source"`
	ResourceID     string             `json:"resource_id"`
	Title          string             `json:"title"`
	AssetType      string             `json:"asset_type"`
	Score          int                `json:"score"`
	Reason         string             `json:"reason"`
	Status         MatchStatus        `json:"status"`
	Target         string             `json:"target"`
	SavePath       string             `json:"save_path"`
	WouldDuplicate bool               `json:"would_duplicate"`
	Capability     DeliveryCapability `json:"capability"`
}

type DryRun struct {
	Mode            string            `json:"mode"`
	Movie           Movie             `json:"movie"`
	Candidates      []DryRunCandidate `json:"candidates"`
	AutoThreshold   int               `json:"auto_threshold"`
	WouldCreateJobs int               `json:"would_create_jobs"`
	GeneratedAt     time.Time         `json:"generated_at"`
}

func (r Resource) DedupHash() string {
	if value := strings.ToLower(strings.TrimSpace(r.Infohash)); value != "" {
		return "btih:" + value
	}
	if value := strings.ToLower(strings.TrimSpace(r.ED2KHash)); value != "" {
		return "ed2k:" + value
	}
	if value := strings.ToLower(strings.TrimSpace(r.TorrentSHA1)); value != "" {
		return "sha1:" + value
	}
	if value := strings.TrimSpace(r.URIHash); value != "" {
		return "uri:" + value
	}
	return "name:" + strings.TrimSpace(r.Name)
}

func HashName(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// RemoteMagnet represents an on-demand supplemental magnet candidate fetched
// from a secondary source without persisting it to the local resource pool.
type RemoteMagnet struct {
	URI           string `json:"uri"`
	Hash          string `json:"hash,omitempty"`
	Name          string `json:"name,omitempty"`
	SizeText      string `json:"size_text,omitempty"`
	SizeBytes     int64  `json:"size_bytes,omitempty"`
	HD            bool   `json:"hd,omitempty"`
	Subtitle      bool   `json:"subtitle,omitempty"`
	PublishedAt   string `json:"published_at,omitempty"`
	AlreadyInPool bool   `json:"already_in_pool,omitempty"`
}
