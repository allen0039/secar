// Package discovery describes which providers may write the catalog and in
// what role. It is intentionally small: clients still own their transport and
// parsing, while this registry makes precedence explicit to API and UI code.
package discovery

import "mgb-light/internal/config"

type Role string

const (
	RolePrimary   Role = "primary"
	RoleSecondary Role = "secondary"
)

type Provider struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Role      Role   `json:"role"`
	Enabled   bool   `json:"enabled"`
	Metadata  bool   `json:"metadata"`
	Discovery bool   `json:"discovery"`
	Ranking   bool   `json:"ranking"`
}

func Registry(cfg config.Config) []Provider {
	return []Provider{
		{
			ID: "avfan", Name: "AVBase/AVFan", Role: RolePrimary, Enabled: true,
			Metadata: true, Discovery: true, Ranking: true,
		},
		{
			ID: "javdb", Name: "JavDB", Role: RoleSecondary,
			Enabled: cfg.JavDB.Enabled, Metadata: cfg.JavDB.Metadata,
			Discovery: cfg.JavDB.Discovery, Ranking: cfg.JavDB.Discovery,
		},
		{
			ID: "javdbapi", Name: "JavDB App API", Role: RoleSecondary,
			Enabled:  cfg.JavDB.Enabled && cfg.JavDB.AppEnabled && cfg.JavDB.AppKey != "",
			Metadata: cfg.JavDB.Metadata, Discovery: cfg.JavDB.Discovery,
			Ranking: cfg.JavDB.Discovery,
		},
		{
			ID: "momo", Name: "MOMO CSV", Role: RoleSecondary, Enabled: true,
			Metadata: true, Discovery: true,
		},
	}
}

func ProviderByID(cfg config.Config, id string) (Provider, bool) {
	for _, provider := range Registry(cfg) {
		if provider.ID == id {
			return provider, true
		}
	}
	return Provider{}, false
}
