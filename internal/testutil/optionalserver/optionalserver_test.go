package optionalserver

import (
	"testing"

	"dgopher/internal/testutil/servers"
)

func TestOptionalCoversProfiledServers(t *testing.T) {
	byAddr := make(map[string]server, len(optional))
	for _, s := range optional {
		byAddr[s.address] = s
	}
	for _, s := range servers.All() {
		if s.Profile == "" {
			continue
		}
		got, ok := byAddr[s.Address()]
		if !ok {
			t.Errorf("profiled server %s (%s, profile %s) is missing from optionalserver.optional", s.Service, s.Address(), s.Profile)
			continue
		}
		if got.profile != s.Profile || got.service != s.Service {
			t.Errorf("optionalserver entry for %s has (%s, %s), want (%s, %s)", s.Address(), got.profile, got.service, s.Profile, s.Service)
		}
	}
}
