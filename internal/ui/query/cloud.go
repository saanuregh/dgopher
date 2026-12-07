package query

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/safety"

	"github.com/duckdb/duckdb-go/v2"
)

// missingExtension is a DuckDB extension a statement failed without, and
// what runs its run again once it is downloaded.
type missingExtension struct {
	name string
	// at is the statement's index in its run.
	at    int
	again func()
}

// missingExtensionOf is the DuckDB extension err says must be installed
// first, nil for another error: DuckDB's own errors alone are read, so
// no other engine's text is taken for one. at is the statement's index
// in its run.
func missingExtensionOf(err error, at int) *missingExtension {
	var duck *duckdb.Error
	if !errors.As(err, &duck) {
		return nil
	}
	if name, ok := db.MissingExtension(err); ok {
		return &missingExtension{name: name, at: at}
	}
	return nil
}

// extensionRerun is called as a run starts. again runs its statements
// again, once the extensions they lacked are downloaded, from the one at
// from to the end: those before it ran already, and run again would
// write twice. They are reviewed again, as a run of the user's is, so a
// write asks as it did. asked is whether this run is such a run again,
// which asks no more.
func (q *Tab) extensionRerun(stmts []safety.Statement, explain *db.ExplainRun, prev *writePreview) (again func(from int), asked bool) {
	asked, q.extensionsAsked = q.extensionsAsked, false
	cn := q.Conn
	var cl *cell
	if q.nb != nil {
		cl = q.nb.running
	}
	again = func(from int) {
		if q.closed || q.Conn != cn {
			return
		}
		if q.Running || q.scan.sizing {
			q.refuse("Not run again: a run is going on. Run it once that ends.")
			return
		}
		if q.refuseWhileResultsWork() {
			return
		}
		rest := stmts[from:]
		q.settlePending(q.replaced(RunStatement), func() {
			if !q.resumeCell(cl) {
				return
			}
			v, ok := q.review(rest)
			if !ok {
				return
			}
			starts := make([]int, len(rest))
			for i, s := range rest {
				starts[i] = s.Start
			}
			q.extensionsAsked = true
			q.runReviewed(v, rest, rest, starts, explain, prev)
		})
	}
	return again, asked
}

// askMissingExtensions asks, once a run ended, to download the DuckDB
// extensions its statements failed without, then to run it again from
// the first statement that failed; a run that is already that asks
// nothing.
func (q *Tab) askMissingExtensions(run *runState, asked bool, again func(from int)) {
	if run.dropped {
		return
	}
	var names []string
	from := -1
	for _, r := range run.results {
		if r.missing == nil {
			continue
		}
		if from < 0 || r.missing.at < from {
			from = r.missing.at
		}
		if !slices.Contains(names, r.missing.name) {
			names = append(names, r.missing.name)
		}
	}
	if from < 0 {
		return
	}
	rerun := func() { again(from) }
	for _, r := range run.results {
		if r.missing != nil {
			r.missing.again = rerun
		}
	}
	if !asked {
		q.a.AskExtensions(q.Conn, names, "Run", rerun)
	}
}

// errorAction is the error panel's own fix for a result, "" when it has
// none: the download of the extension it failed without, as when the
// question was cancelled, or cloud access for a DuckDB file that has none.
func (q *Tab) errorAction(r *result) (label, tip string, run func()) {
	if m := r.missing; m != nil && m.again != nil {
		label = "Download " + m.name
		if size := db.ExtensionSize(m.name); size != "" {
			label += " (" + size + ")"
		}
		return label + "…", "Download DuckDB's " + m.name + " extension, then run again", func() {
			q.a.AskExtensions(q.Conn, []string{m.name}, "Run", m.again)
		}
	}
	if r.cloudOff != "" {
		if file, on := q.a.CloudAccessFile(q.Conn); file != "" && !on {
			return "Allow Cloud Access…", "Let this DuckDB file read cloud storage, then reconnect it", func() { q.a.AskCloudAccess(q.Conn) }
		}
	}
	return "", "", nil
}

// storageSigner names the storage credential that signs a URL, with its
// environment, as Host.StorageSigner gives it.
type storageSigner = func(url string) (name string, env db.Environment, ok bool)

// reviewSQL is the policy's verdict on statements: safety.ReviewSQL's,
// with what their writes to cloud files ask, by the credentials that
// signer says sign them (safety.ReviewStorageWrites).
func reviewSQL(cfg *db.Config, an []safety.Statement, signer storageSigner) safety.Verdict {
	v := safety.ReviewSQL(cfg, an)
	v.Add(safety.ReviewStorageWrites(cfg, an, signer))
	return v
}

// cloudOffOf is where a DuckDB without cloud access refused to read
// from, by the file system err names: "S3", "the web", "Azure"; "" for
// another error. DuckDB names only the file system, not the URL.
func cloudOffOf(err error) string {
	var duck *duckdb.Error
	if !errors.As(err, &duck) || !strings.Contains(duck.Msg, "has been disabled by configuration") {
		return ""
	}
	switch msg := duck.Msg; {
	case strings.Contains(msg, "S3FileSystem"):
		return "S3"
	case strings.Contains(msg, "HTTPFileSystem"):
		return "the web"
	case strings.Contains(msg, "Azure"):
		return "Azure"
	case strings.Contains(msg, "HuggingFace"):
		return "Hugging Face"
	}
	return "the cloud"
}

// cloudOffCard words the error card of a DuckDB file's read refused for
// want of cloud access: its title says so, DuckDB's own text becomes the
// detail, and the hint returned says why reads are off. Another error's
// card keeps its words, and its hint is returned.
func (q *Tab) cloudOffCard(r *result, info *db.ErrorInfo) string {
	if r.cloudOff == "" {
		return r.errHint
	}
	file, _ := q.a.CloudAccessFile(q.Conn)
	if file == "" {
		return r.errHint // an in-memory DuckDB, which a typed SET turned off
	}
	if info.Detail == "" {
		info.Detail = info.Message
	} else {
		info.Detail = info.Message + "\n" + info.Detail
	}
	info.Message = "Cloud access is off for " + filepath.Base(file)
	info.Hint = ""
	return "This query tried to read from " + r.cloudOff + ". Cloud reads are off for DuckDB files until you allow them, " +
		"so a shared file's views can't read your private buckets."
}
