package db

var _ KeyValueRules = valkeyEngine{}

// valkeyEngine is Valkey, the open-source fork of Redis 7.2: Redis's
// rules but for its name and URLs.
type valkeyEngine struct{ redisEngine }

func (valkeyEngine) Label() string { return "Valkey" }
func (valkeyEngine) Base() Engine  { return Redis }

// ColorHex is the blue of Valkey's logo: the project publishes no colour.
func (valkeyEngine) ColorHex() string     { return "#6983ff" }
func (valkeyEngine) Mark() string         { return "VK" }
func (valkeyEngine) urlSchemes() []string { return []string{"valkey", "valkeys"} }

// containerImage: as Redis's, with Bitnami's key
// (https://github.com/bitnami/containers/tree/main/bitnami/valkey).
func (valkeyEngine) containerImage() containerImage {
	return containerImage{
		repos:  []string{"valkey/valkey", "valkey/valkey-bundle", "bitnami/valkey"},
		logins: []containerLogin{{password: "VALKEY_PASSWORD"}},
	}
}

// ClusterDatabases: from Valkey 9.0, with the servers' cluster-databases.
func (valkeyEngine) ClusterDatabases() bool { return true }

// BloomFilterType is valkey-bloom's.
func (valkeyEngine) BloomFilterType() string { return "bloomfltr" }
func (valkeyEngine) NoSearchNote() string {
	return "This server has no Valkey Search: it comes with valkey-bundle, or as the valkey-search module."
}
