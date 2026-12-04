package deliveryroute

// Route describes a source and asset pair that can be handed to a supported
// delivery target. Keeping this table outside the delivery implementation lets
// read-only consumers, such as recommendations, reuse it without creating an
// import cycle through the Store.
type Route struct {
	SourceID  string
	AssetType string
	Target    string
}

const (
	TargetQBittorrent = "qbittorrent"
	TargetCloudDrive2 = "clouddrive2"
	SourceSehuatang   = "sehuatang"
	SourceAgaghhh     = "agaghhh"
)

// Routes returns the source-aware delivery matrix. The list contains only
// routes whose target capability is supported; unsupported combinations are
// intentionally absent.
func Routes() []Route {
	return []Route{
		{SourceID: SourceSehuatang, AssetType: "magnet", Target: TargetQBittorrent},
		{SourceID: SourceSehuatang, AssetType: "torrent_file", Target: TargetQBittorrent},
		{SourceID: SourceSehuatang, AssetType: "ed2k", Target: TargetCloudDrive2},
		{SourceID: SourceAgaghhh, AssetType: "magnet", Target: TargetCloudDrive2},
		{SourceID: SourceAgaghhh, AssetType: "ed2k", Target: TargetCloudDrive2},
	}
}
