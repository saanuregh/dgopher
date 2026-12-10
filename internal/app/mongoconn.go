package app

import (
	"strings"

	"dgopher/internal/db"
)

// mongoSummary describes how a MongoDB connection finds its servers, as
// a connection's summary lists it; none for another family's.
func mongoSummary(cfg *db.Config) []string {
	if !cfg.Engine.IsDocument() {
		return nil
	}
	m := cfg.Mongo
	var parts []string
	if m.SRV {
		parts = append(parts, "DNS SRV")
	}
	if len(m.Hosts) > 0 {
		parts = append(parts, "hosts "+strings.Join(m.Hosts, ", "))
	}
	if m.ReplicaSet != "" {
		parts = append(parts, "replica set "+m.ReplicaSet)
	}
	if m.DirectConnection {
		parts = append(parts, "direct")
	}
	return parts
}
