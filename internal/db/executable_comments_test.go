package db

import (
	"testing"

	"dgopher/internal/sqltext"
)

// An engine's rule for executable comments and the lexer's, which
// ClassifyExecutable follows, must agree, or the safety policy and the
// classifier read different code.
func TestExecutableCommentsMatchLexDialect(t *testing.T) {
	for _, e := range Engines() {
		r, ok := SQL(e)
		if !ok {
			continue
		}
		if got, want := r.ExecutableComments(), sqltext.HasExecutableComments(LexDialect(e)); got != want {
			t.Errorf("%s: ExecutableComments() = %v, but sqltext.HasExecutableComments(%v) = %v", e, got, LexDialect(e), want)
		}
	}
}
