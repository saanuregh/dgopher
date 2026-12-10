// Package mongoserver says where the MongoDB integration tests' servers
// are (compose.yaml): a one-member replica set and a standalone server.
// Each URI can be overridden by an environment variable.
package mongoserver

import (
	"os"
	"testing"

	"dgopher/internal/testutil"
	"dgopher/internal/testutil/optionalserver"
	"dgopher/internal/testutil/servers"
)

// Primary returns the URI of the replica set rs0's primary, which has
// transactions and change streams, or DGOPHER_MONGO_URL.
func Primary(t *testing.T) string {
	t.Helper()
	testutil.Integration(t)
	return uri("DGOPHER_MONGO_URL", servers.MongoPrimary.MongoURI())
}

// Standalone returns the URI of the standalone server, or
// DGOPHER_MONGO_STANDALONE_URL, and skips the test when the default
// server is not running.
func Standalone(t *testing.T) string {
	t.Helper()
	testutil.Integration(t)
	return optional(t, "DGOPHER_MONGO_STANDALONE_URL", servers.MongoStandalone.MongoURI(), servers.MongoStandalone.Service)
}

func optional(t *testing.T, env, fallback, service string) string {
	t.Helper()
	if v := os.Getenv(env); v != "" {
		return v
	}
	optionalserver.SkipUnless(t, service)
	return fallback
}

func uri(env, fallback string) string {
	if v := os.Getenv(env); v != "" {
		return v
	}
	return fallback
}
