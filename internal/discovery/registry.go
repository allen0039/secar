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
	return RegistryFromFlags(
		cfg.JavDB.Enabled,
		cfg.JavDB.Metadata,
		cfg.JavDB.Discovery,
		cfg.JavDB.Ranking,
		cfg.JavDB.Enabled && cfg.JavDB.AppEnabled && cfg.JavDB.AppKey != "",
	)
}

func RegistryFromFlags(javdbEnabled, javdbMetadata, javdbDiscovery, javdbRanking, javdbAppEnabled bool) []Provider {
	return []Provider{
		{
			ID: "avfan", Name: "AVBase/AVFan", Role: RolePrimary, Enabled: true,
			Metadata: true, Discovery: true, Ranking: true,
		},
		{
			ID: "javdb", Name: "JavDB", Role: RoleSecondary,
			Enabled: javdbEnabled, Metadata: javdbEnabled && javdbMetadata,
			Discovery: javdbEnabled && javdbDiscovery, Ranking: javdbEnabled && javdbRanking,
		},
		{
			ID: "javdbapi", Name: "JavDB App API", Role: RoleSecondary,
			Enabled:   javdbEnabled && javdbAppEnabled,
			Metadata:  javdbEnabled && javdbMetadata,
			Discovery: javdbEnabled && javdbDiscovery,
			Ranking:   javdbEnabled && javdbRanking,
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
