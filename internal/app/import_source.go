package app

import (
	"strings"

	"mgb-light/internal/config"
	"mgb-light/internal/importer/momo"
)

// ImportSourceInfo resolves the metadata used when a resource CSV import has to
// create a source that does not exist yet. Existing sources are never updated;
// this only supplies a known display name and the configured base URL, so an
// import can neither guess a domain nor overwrite a configured one.
func ImportSourceInfo(cfg config.Config, id string) (string, string) {
	name, baseURL := momo.DefaultSourceInfo(id)
	if source, ok := cfg.Sources[strings.TrimSpace(id)]; ok {
		if configured := strings.TrimSpace(source.BaseURL); configured != "" {
			baseURL = configured
		}
	}
	return name, baseURL
}
