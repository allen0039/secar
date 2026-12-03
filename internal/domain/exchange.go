package domain

import "time"

const ExchangeFormat = "mgb-light.resource-exchange/v1"

// ExchangePost is a portable content post. BodyText is intentionally not on
// ContentPost's JSON contract, so it is carried explicitly in exchange bundles.
type ExchangePost struct {
	ID            string         `json:"id,omitempty"`
	SourceID      string         `json:"source_id"`
	ExternalID    string         `json:"external_id"`
	ForumID       string         `json:"forum_id,omitempty"`
	Title         string         `json:"title"`
	URL           string         `json:"url,omitempty"`
	Author        string         `json:"author,omitempty"`
	PublishedAt   string         `json:"published_at,omitempty"`
	Images        []string       `json:"images,omitempty"`
	BodyText      string         `json:"body_text,omitempty"`
	ParseWarnings []string       `json:"parse_warnings,omitempty"`
	Metadata      map[string]any `json:"metadata,omitempty"`
}

type ExchangeResource struct {
	Resource
	URI           string `json:"uri"`
	PayloadBase64 string `json:"payload_base64,omitempty"`
	PayloadName   string `json:"payload_name,omitempty"`
	PayloadMIME   string `json:"payload_mime,omitempty"`
	PayloadSHA256 string `json:"payload_sha256,omitempty"`
}

// ExchangeBundle is deliberately versioned and self-describing. Importers must
// reject unknown formats rather than guessing at field semantics.
type ExchangeBundle struct {
	Format     string             `json:"format"`
	ExportedAt time.Time          `json:"exported_at"`
	Movies     []Movie            `json:"movies"`
	Posts      []ExchangePost     `json:"posts"`
	Resources  []ExchangeResource `json:"resources"`
}

type ExchangeImportOptions struct {
	FileName    string
	DryRun      bool
	BatchSize   int
	ImportPosts bool
}

type ExchangeImportStats struct {
	MoviesCreated    int `json:"movies_created"`
	MoviesUpdated    int `json:"movies_updated"`
	PostsCreated     int `json:"posts_created"`
	PostsUpdated     int `json:"posts_updated"`
	ResourcesCreated int `json:"resources_created"`
	ResourcesSkipped int `json:"resources_skipped"`
	Rows             int `json:"rows"`
	Attachments      int `json:"attachments"`
}
