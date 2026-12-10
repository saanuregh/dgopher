package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/redact"
	"dgopher/internal/storage"
	"dgopher/internal/store"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"
)

// largeScan is the total size of cloud files over which a run asks
// first, once per tab; tests lower it.
var largeScan int64 = 1 << 30

// scanSizeTimeout is how long the files' sizing may take before the run
// goes on without it; tests shorten it.
var scanSizeTimeout = 5 * time.Second

// CloudScan is how cn sizes and signs the cloud files its statements
// name: nil off DuckDB, and on a DuckDB file not allowed cloud access,
// which reads none. It reads the settings, so it runs on the main thread.
func (a *App) CloudScan(cn *connection.Conn) *query.CloudScan {
	g := a.cloudAccessFor(cn)
	if g == nil || !g.allowed {
		return nil
	}
	sec, creds := a.st.Secrets(), g.creds
	return &query.CloudScan{
		Limit:    largeScan,
		Signer:   func(url string) (string, string) { return scanSigner(creds, url) },
		Estimate: func(ctx context.Context, urls []string) []query.ScanSize { return estimateScan(ctx, g, sec, urls) },
	}
}

// scanSigner names what signs a read of url among creds, as Open URL
// does: short for the footer, and as "Signed by …" says it, "" for a
// read nothing signs.
func scanSigner(creds []storage.Credential, url string) (short, signedBy string) {
	if c, ok := storage.Signer(creds, url); ok {
		return c.Name, c.Name
	}
	short, _ = urlSigner(creds, url)
	if storage.Service(url) == "s3" {
		return short, "your AWS chain"
	}
	return short, ""
}

// estimateScan sizes the files each URL matches, with g's credentials,
// giving up after scanSizeTimeout. A URL whose scheme is not sized from
// a listing, or whose sizing failed, says why.
func estimateScan(ctx context.Context, g *cloudGrant, sec store.Secrets, urls []string) []query.ScanSize {
	out := make([]query.ScanSize, len(urls))
	var sized []string
	var at []int
	for i, u := range urls {
		if !sizedScheme(u) {
			out[i].Why = "DuckDB would download " + storage.Scheme(u) + " files to size them, so they are not sized before a run"
			continue
		}
		sized, at = append(sized, u), append(at, i)
	}
	if len(sized) == 0 {
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, scanSizeTimeout)
	defer cancel()
	type answer struct {
		sizes []query.ScanSize
		err   error
	}
	done := make(chan answer, 1)
	go func() {
		// This goroutine may outlive the caller's recover, so a panic in
		// the sizing comes back as the sizing's error.
		defer func() {
			if p := recover(); p != nil {
				done <- answer{err: fmt.Errorf("sizing stopped on an internal error: %v", p)}
			}
		}()
		access, _ := g.access(sec)
		sizes, err := sizeScan(ctx, access, sized)
		done <- answer{sizes, err}
	}()
	var ans answer
	// The sizing may not stop as soon as asked: the run does not wait.
	select {
	case ans = <-done:
	case <-ctx.Done():
		ans.err = ctx.Err()
	}
	if ans.err == nil && len(ans.sizes) != len(sized) {
		ans.err = errors.New("the sizing answered for other files")
	}
	for j, i := range at {
		if ans.err != nil {
			out[i].Why = scanSizeError(ans.err)
			continue
		}
		out[i] = ans.sizes[j]
	}
	return out
}

// scanSizeError says why a sizing failed, in one line.
func scanSizeError(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Sprintf("sizing the files took over %s", scanSizeTimeout)
	}
	if name, ok := db.MissingExtension(err); ok {
		return "DuckDB's " + name + " extension is not downloaded yet"
	}
	return "could not size the files: " + widgets.FirstLine(redact.Secrets(err.Error()))
}

// sizeScan counts the files each URL matches and their bytes in one
// query, on a DuckDB of its own with access, so no query of the
// connection waits on it. read_blob reads S3's sizes from the listing,
// without the files. Tests replace it.
var sizeScan = func(ctx context.Context, access *db.CloudAccess, urls []string) ([]query.ScanSize, error) {
	d, err := db.OpenScratchDuckDB(access)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	parts := make([]string, len(urls))
	for i, u := range urls {
		parts[i] = fmt.Sprintf("SELECT %d AS i, count(*)::BIGINT, coalesce(sum(size), 0)::BIGINT FROM read_blob(%s)", i, db.Literal(db.DuckDB, u))
	}
	rows, err := d.QueryContext(ctx, strings.Join(parts, " UNION ALL "))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]query.ScanSize, len(urls))
	for rows.Next() {
		var i int
		var s query.ScanSize
		if err := rows.Scan(&i, &s.Files, &s.Bytes); err != nil {
			return nil, err
		}
		if i >= 0 && i < len(out) {
			out[i] = s
		}
	}
	return out, rows.Err()
}
