package safety

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sync/atomic"

	"dgopher/internal/db"
	"dgopher/internal/redact"
	"dgopher/internal/sqlfile"
	"dgopher/internal/sqltext"
)

// maxDangerous is how many destructive statements a survey names.
const maxDangerous = 20

// FileStatement is a statement of a file of SQL by its line, its
// secrets hidden.
type FileStatement struct {
	Line int
	SQL  string
}

// FileSurvey is what a file of SQL holds, as the safety policy reads it.
type FileSurvey struct {
	Hash       string
	Statements int
	Verbs      map[string]int
	Dangerous  []FileStatement // the first destructive statements
	More       int             // destructive statements past those
	TxControl  bool            // the file holds BEGIN, COMMIT and the like
	Verdict    Verdict
}

// SurveyFile reads a file of SQL through, reviewing each statement as
// the policy reviews an editor's, its writes to cloud files by the
// credentials signer names, and counting what it holds. progress is the
// bytes read so far.
func SurveyFile(ctx context.Context, cfg *db.Config, signer func(string) (string, db.Environment, bool), file io.Reader, progress *atomic.Int64) (FileSurvey, error) {
	sum := FileSurvey{Verbs: map[string]int{}}
	h := sha256.New()
	r := sqlfile.NewReader(io.TeeReader(file, h), db.LexDialect(cfg.Engine))
	// begun is the line of the BEGIN of the transaction the file holds
	// open, 0 for none; held is the line of the first write that opened a
	// transaction while autocommit was off; commits and atOnce count the
	// statements that commit it implicitly or take effect at once, which
	// the prompt names up to maxImplicitCommits of each.
	begun, held := 0, 0
	autocommitOff := false
	commits, atOnce := 0, 0
	const maxImplicitCommits = 5
	warnAtOnce := func(line, txLine int, s Statement) {
		sum.Verdict.Confirm = true
		if atOnce++; atOnce <= maxImplicitCommits {
			reason := fmt.Sprintf("line %d: %s takes effect at once in the transaction begun at line %d: if the file fails later, it stays", line, takesEffectName(cfg.Engine, s), txLine)
			if OutsideTransaction(cfg.Engine, s.SQL) {
				reason += ", and it should run outside a transaction, as inside one the server refuses it or runs it another way"
			}
			sum.Verdict.Reasons = append(sum.Verdict.Reasons, reason)
		}
	}
	for {
		st, err := r.Next()
		progress.Store(r.Read())
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return sum, err
		}
		if err := ctx.Err(); err != nil {
			return sum, err
		}
		an := Analyze(cfg, []string{st.SQL})
		sum.Statements++
		verb := cmp.Or(an[0].Analysis.Verb, "other")
		sum.Verbs[verb]++
		sum.TxControl = sum.TxControl || an[0].Analysis.Class == sqltext.Transaction
		if an[0].Analysis.Dangerous {
			if len(sum.Dangerous) < maxDangerous {
				sum.Dangerous = append(sum.Dangerous, FileStatement{Line: st.Line, SQL: redact.Secrets(st.SQL)})
			} else {
				sum.More++
			}
		}
		sum.Verdict.Add(ReviewSQL(cfg, an))
		sum.Verdict.Add(ReviewStorageWrites(cfg, an, signer))
		if sum.Verdict.Blocked != "" {
			return sum, fmt.Errorf("line %d: %s", st.Line, sum.Verdict.Blocked)
		}
		txLine := cmp.Or(begun, held)
		inTx := txLine > 0
		switch {
		case inTx && CommitsImplicitly(cfg.Engine, an[0]):
			sum.Verdict.Confirm = true
			if commits++; commits <= maxImplicitCommits {
				sum.Verdict.Reasons = append(sum.Verdict.Reasons, fmt.Sprintf("line %d: %s commits the transaction begun at line %d: if the file fails later, what ran up to it stays", st.Line, verb, txLine))
			}
			begun, held = 0, 0
		case inTx && TakesEffectAtOnce(cfg.Engine, an[0]):
			warnAtOnce(st.Line, txLine, an[0])
		}
		switch {
		case BeginsTransaction(an[0]):
			begun, held = st.Line, 0
		case CommitsOrRollsBack(cfg.Engine, an[0]):
			begun, held = 0, 0
		case WritesInTransaction(cfg.Engine, an[0]):
			if begun == 0 && autocommitOff && held == 0 {
				held = st.Line
				if !inTx && TakesEffectAtOnce(cfg.Engine, an[0]) {
					warnAtOnce(st.Line, held, an[0])
				}
			}
		}
		if on, ok := db.SetsAutocommit(cfg.Engine, PolicyText(cfg.Engine, st.SQL)); ok {
			autocommitOff = !on
			if !on {
				sum.TxControl = true
			}
		}
	}
	if commits > maxImplicitCommits {
		sum.Verdict.Reasons = append(sum.Verdict.Reasons, fmt.Sprintf("%d more statements commit a transaction the file began", commits-maxImplicitCommits))
	}
	if atOnce > maxImplicitCommits {
		sum.Verdict.Reasons = append(sum.Verdict.Reasons, fmt.Sprintf("%d more statements take effect at once in a transaction the file began", atOnce-maxImplicitCommits))
	}
	sum.Hash = hex.EncodeToString(h.Sum(nil))
	if sum.Statements == 0 {
		return sum, errors.New("the file holds no statements")
	}
	return sum, nil
}
