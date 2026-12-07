package app

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"slices"
	"strings"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/storage"
	"dgopher/internal/store"
)

// storageSecretKey is the keychain key of a storage credential's secret,
// scoped to its project's folder as connections' secrets are.
func storageSecretKey(p *project.Project, id string) string {
	return "storage/" + p.Prefix + id + "/secret"
}

// needsSecret says whether a credential's sign-in reads a secret from the
// keychain; the chains read the computer's own sign-in.
func needsSecret(c storage.Credential) bool {
	return c.SignIn == storage.Keys || c.SignIn == storage.ConnectionString
}

// loadStorageSecret reads a credential's secret from sec: "" with no
// error when there is none to read.
func loadStorageSecret(sec store.Secrets, p *project.Project, c storage.Credential) (string, error) {
	if !needsSecret(c) || !sec.Available() {
		return "", nil
	}
	v, err := sec.Get(storageSecretKey(p, c.ID))
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return v, err
}

// saveStorageSecret keeps c's secret in the keychain, or removes it when
// c has none.
func (a *App) saveStorageSecret(p *project.Project, c storage.Credential) error {
	sec := a.st.Secrets()
	if !sec.Available() {
		return nil
	}
	if c.Secret == "" || !needsSecret(c) {
		return sec.Delete(storageSecretKey(p, c.ID))
	}
	return sec.Set(storageSecretKey(p, c.ID), c.Secret)
}

// deleteStorageSecret removes the secret of p's credential id from the
// keychain, as when the credential is deleted.
func (a *App) deleteStorageSecret(p *project.Project, id string) error {
	sec := a.st.Secrets()
	if !sec.Available() {
		return nil
	}
	return sec.Delete(storageSecretKey(p, id))
}

// cloudGrant is what a DuckDB connection may reach beyond local files, as
// decided on the main thread; its secrets are read off it, by access,
// which changes nothing of it: goroutines may read one grant at once.
type cloudGrant struct {
	allowed bool
	project *project.Project
	creds   []storage.Credential
}

// cloudAccessFor is the cloud access cn opens with, nil for any engine
// but DuckDB: an in-memory DuckDB, as the Files connection, may read
// cloud storage with its project's credentials; a DuckDB file only once
// the user allowed its path, since a shared file's views would otherwise
// read whatever their author chose. It reads the settings and the
// project, so it runs on the main thread.
func (a *App) cloudAccessFor(cn *connection.Conn) *cloudGrant {
	file, ok := duckDBFile(cn)
	if !ok {
		return nil
	}
	g := &cloudGrant{allowed: file == "" || a.settings.CloudAccessAllowed(file)}
	if g.allowed && cn.Project != nil {
		g.project, g.creds = cn.Project, slices.Clone(cn.Project.StorageCredentials)
	}
	return g
}

// duckDBFile is the file a DuckDB connection opens, "" for an in-memory
// one; false for any other engine.
func duckDBFile(cn *connection.Conn) (string, bool) {
	if cn.Config.Engine != db.DuckDB {
		return "", false
	}
	if cn.Config.Database == ":memory:" {
		return "", true
	}
	return cn.Config.Database, true
}

// access reads the credentials' secrets from sec, off the main thread, and
// returns what db.Config.Cloud takes, with the credentials it loads by
// secret name. A credential whose secret cannot be read, or that is
// incomplete, is left out: the navigator shows why.
func (g *cloudGrant) access(sec store.Secrets) (*db.CloudAccess, map[string]string) {
	if g == nil {
		return nil, nil
	}
	ca := &db.CloudAccess{Allowed: g.allowed}
	names := map[string]string{}
	for _, c := range g.creds {
		secret, err := loadStorageSecret(sec, g.project, c)
		if err != nil {
			log.Printf("storage credential %s: %v", c.Name, err)
			continue
		}
		c.Secret = secret
		if c.ID == "" || c.Validate() != nil {
			continue
		}
		names[c.SecretName()] = c.Name
		ca.Secrets = append(ca.Secrets, c.SecretSQL())
	}
	return ca, names
}

// appSecrets are the names of the secrets DuckDB d holds that are the
// app's, by their prefix (storage.Credential.SecretName).
func appSecrets(ctx context.Context, d *sql.DB) ([]string, error) {
	rows, err := d.QueryContext(ctx, `SELECT name FROM duckdb_secrets() WHERE name LIKE 'dg\_%' ESCAPE '\' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

// credentialsLoaded is the audit's note of the credentials DuckDB d
// holds, of names (access's), by credential name: those DuckDB took, as
// one whose extension is missing is skipped.
func credentialsLoaded(ctx context.Context, d *sql.DB, names map[string]string) string {
	if len(names) == 0 {
		return ""
	}
	held, err := appSecrets(ctx, d)
	if err != nil {
		log.Println("storage credentials:", err)
		return ""
	}
	var loaded []string
	for _, secret := range held {
		if names[secret] != "" {
			loaded = append(loaded, names[secret])
		}
	}
	if len(loaded) == 0 {
		return ""
	}
	return ", storage credentials loaded: " + strings.Join(loaded, ", ")
}
