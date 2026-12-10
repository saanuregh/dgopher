package safety

import (
	"fmt"

	"dgopher/internal/cloudstorage"
	"dgopher/internal/db"
)

// ReviewStorageWrites applies the policy to the cloud files statements
// write (cloudstorage.WriteTargets), by the environment of the storage
// credential that signs each, whatever the connection's own: a write
// under a production credential's scope asks for that credential's name
// typed, one under a staging credential's asks. signer names the
// credential that signs a URL, false for none; nil, as for a connection
// without cloud access, signs nothing.
func ReviewStorageWrites(cfg *db.Config, stmts []Statement, signer func(url string) (name string, env db.Environment, ok bool)) Verdict {
	var v Verdict
	if signer == nil {
		return v
	}
	for _, s := range stmts {
		writer := "COPY"
		if s.Analysis.Verb == "EXPORT" {
			writer = "EXPORT DATABASE"
		}
		for _, url := range cloudstorage.WriteTargets(cfg.Engine, PolicyText(cfg.Engine, s.SQL)) {
			name, env, ok := signer(url)
			if !ok || env != db.Production && env != db.Staging {
				continue
			}
			v.Confirm = true
			// A pre-signed URL's signature stays out of the question.
			v.Reasons = append(v.Reasons, fmt.Sprintf("%s writes to %s, signed by %s (%s)", writer, cloudstorage.WithoutQuery(url), name, env.Label()))
			if env == db.Production && !v.TypeName {
				v.TypeName, v.TypeWhat = true, name
			}
		}
	}
	v.Reasons = dedupe(v.Reasons)
	return v
}
