package mongoserver

import (
	"testing"

	"dgopher/internal/testutil/servers"
)

func TestURIOverride(t *testing.T) {
	primaryURI := servers.MongoPrimary.MongoURI()
	t.Setenv("DGOPHER_MONGO_URL", "")
	if got := uri("DGOPHER_MONGO_URL", primaryURI); got != primaryURI {
		t.Errorf("unset: %q", got)
	}
	t.Setenv("DGOPHER_MONGO_URL", "mongodb://elsewhere")
	if got := uri("DGOPHER_MONGO_URL", primaryURI); got != "mongodb://elsewhere" {
		t.Errorf("set: %q", got)
	}
}
