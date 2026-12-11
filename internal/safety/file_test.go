package safety

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"dgopher/internal/db"
)

func surveyText(t *testing.T, cfg *db.Config, text string) (FileSurvey, error) {
	t.Helper()
	var progress atomic.Int64
	sum, err := SurveyFile(context.Background(), cfg, nil, strings.NewReader(text), &progress)
	if err == nil && progress.Load() != int64(len(text)) {
		t.Fatalf("progress %d of %d bytes", progress.Load(), len(text))
	}
	return sum, err
}

// The survey follows the transactions a MySQL file begins and ends itself:
// a statement inside one that commits it implicitly, as CREATE INDEX does,
// makes the run ask first, by its line and the BEGIN's.
func TestSurveyFileWarnsImplicitCommit(t *testing.T) {
	t.Parallel()
	my := &db.Config{ID: "my", Name: "my", Engine: db.MySQL, Env: db.Development}
	pg := &db.Config{ID: "pg", Name: "pg", Engine: db.Postgres, Env: db.Development}
	for _, c := range []struct {
		cfg  *db.Config
		text string
		want string // the reason, "" for none
	}{
		{my, "BEGIN;\nINSERT INTO t VALUES (1);\nCREATE INDEX i ON t (a);\nINSERT INTO t VALUES (2);\nCOMMIT;\n",
			"line 3: CREATE commits the transaction begun at line 1"},
		{my, "START TRANSACTION;\nSAVEPOINT s;\nINSERT INTO t VALUES (1);\nROLLBACK TO SAVEPOINT s;\n/*!50000 ALTER TABLE t ADD COLUMN c INT */;\nCOMMIT;\n",
			"line 5: ALTER commits the transaction begun at line 1"},
		{my, "BEGIN;\nINSERT INTO t VALUES (1);\nBEGIN;\nINSERT INTO t VALUES (2);\nCOMMIT;\n",
			"line 3: BEGIN commits the transaction begun at line 1"},
		{my, "INSERT INTO t VALUES (1);\nCREATE INDEX i ON t (a);\n", ""},
		{my, "BEGIN;\nINSERT INTO t VALUES (1);\nCOMMIT;\nCREATE INDEX i ON t (a);\n", ""},
		{my, "BEGIN;\nINSERT INTO t VALUES (1);\nROLLBACK;\nALTER TABLE t ADD COLUMN c INT;\n", ""},
		{my, "BEGIN;\nCREATE TEMPORARY TABLE x (a INT);\nCOMMIT;\n", ""},
		{pg, "BEGIN;\nINSERT INTO t VALUES (1);\nCREATE INDEX i ON t (a);\nCOMMIT;\n", ""},
	} {
		sum, err := surveyText(t, c.cfg, c.text)
		if err != nil {
			t.Fatalf("%q: %v", c.text, err)
		}
		i := slices.IndexFunc(sum.Verdict.Reasons, func(r string) bool { return strings.Contains(r, "commits the transaction begun at") })
		switch {
		case c.want == "" && (i >= 0 || sum.Verdict.Confirm):
			t.Errorf("%s %q warned: %+v", c.cfg.Engine, c.text, sum.Verdict)
		case c.want != "" && (i < 0 || !strings.HasPrefix(sum.Verdict.Reasons[i], c.want) || !sum.Verdict.Confirm):
			t.Errorf("%s %q: %+v, want %q", c.cfg.Engine, c.text, sum.Verdict, c.want)
		}
	}
	// Many are named up to a few, and counted past them.
	sum, err := surveyText(t, my, strings.Repeat("BEGIN;\nINSERT INTO t VALUES (1);\nALTER TABLE t ADD COLUMN c INT;\nCOMMIT;\n", 7))
	if err != nil {
		t.Fatal(err)
	}
	if r := sum.Verdict.Reasons; len(r) != 6 || !strings.HasPrefix(r[4], "line 19: ") || r[5] != "2 more statements commit a transaction the file began" {
		t.Fatalf("reasons %q", r)
	}
}

// The survey counts the file's statements by verb, hashes it, and names
// its destructive statements by line, up to maxDangerous.
func TestSurveyFileCountsAndNamesDangerous(t *testing.T) {
	t.Parallel()
	pg := &db.Config{ID: "pg", Name: "pg", Engine: db.Postgres, Env: db.Development}
	text := "INSERT INTO t VALUES (1);\nDROP TABLE gone;\n" + strings.Repeat("TRUNCATE t;\n", maxDangerous)
	sum, err := surveyText(t, pg, text)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Statements != 2+maxDangerous || sum.Verbs["INSERT"] != 1 || sum.Verbs["TRUNCATE"] != maxDangerous || len(sum.Hash) != 64 {
		t.Fatalf("survey: %d statements %v hash %q", sum.Statements, sum.Verbs, sum.Hash)
	}
	if len(sum.Dangerous) != maxDangerous || sum.More != 1 || sum.Dangerous[0] != (FileStatement{Line: 2, SQL: "DROP TABLE gone"}) {
		t.Fatalf("dangerous %+v, %d more", sum.Dangerous, sum.More)
	}
	if _, err := surveyText(t, pg, "-- nothing\n"); err == nil || err.Error() != "the file holds no statements" {
		t.Fatalf("an empty file: %v", err)
	}
}
