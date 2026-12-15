// Package cloudstorage models a project's cloud storage credentials and reads
// storage URLs out of SQL. It is pure: it neither opens a database nor
// draws anything, so the DuckDB open path and the UI share one set of rules.
package cloudstorage

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"dgopher/internal/db"
)

// Kind is the storage service a credential signs in to.
type Kind string

const (
	S3           Kind = "s3"
	S3Compatible Kind = "s3-compatible"
	R2           Kind = "r2"
	GCS          Kind = "gcs"
	Azure        Kind = "azure"
)

// SignIn is how a credential proves who it is.
type SignIn string

const (
	// AWSChain reads the AWS SDK's own chain (environment, profile, SSO),
	// so no secret is kept in the app.
	AWSChain         SignIn = "aws-chain"
	Keys             SignIn = "keys"
	AzureCLI         SignIn = "azure-cli"
	ManagedIdentity  SignIn = "managed-identity"
	ConnectionString SignIn = "connection-string"
)

// Credential is one storage credential of a project, as kept in dgopher.json.
type Credential struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind Kind   `json:"kind"`
	// Scope is the URL prefix the credential signs, such as
	// "s3://bucket/prefix/"; DuckDB picks a secret by it.
	Scope string `json:"scope"`
	// Env is as db.Config's; empty means Development.
	Env       db.Environment `json:"environment,omitempty"`
	SignIn    SignIn         `json:"signIn"`
	Profile   string         `json:"profile,omitempty"`
	Region    string         `json:"region,omitempty"`
	Endpoint  string         `json:"endpoint,omitempty"`
	PathStyle bool           `json:"pathStyle,omitempty"`
	// NoTLS is for s3-compatible servers only; HTTPS is the default.
	NoTLS bool `json:"noTLS,omitempty"`
	// Account is the R2 account ID or the Azure storage account.
	Account string `json:"account,omitempty"`
	KeyID   string `json:"keyID,omitempty"`
	// Secret lives in the keychain, never in the project file.
	Secret string `json:"-"`
}

// signIns lists the sign-ins each kind accepts.
var signIns = map[Kind][]SignIn{
	S3:           {AWSChain, Keys},
	S3Compatible: {Keys},
	R2:           {Keys},
	GCS:          {Keys},
	Azure:        {AzureCLI, ManagedIdentity, ConnectionString},
}

// scopeSchemes lists the URL schemes a kind's scope may start with, as
// folded by canonicalScheme: an s3a:// or gcs:// scope is valid, and
// signs only URLs written with that scheme.
var scopeSchemes = map[Kind][]string{
	S3:           {"s3"},
	S3Compatible: {"s3"},
	R2:           {"r2"},
	GCS:          {"gs"},
	Azure:        {"az", "azure", "abfss"},
}

// Validate reports the first required field the credential's kind and
// sign-in lack, so the form and the project loader refuse the same things.
func (c Credential) Validate() error {
	allowed, ok := signIns[c.Kind]
	switch {
	case !ok:
		return fmt.Errorf("unknown storage kind %q", c.Kind)
	case strings.TrimSpace(c.Name) == "":
		return errors.New("a credential needs a name")
	case c.Env != "" && !slices.Contains(db.Environments(), c.Env):
		return fmt.Errorf("unknown environment %q", c.Env)
	case !slices.Contains(allowed, c.SignIn):
		return fmt.Errorf("sign-in %q does not work with %s", c.SignIn, c.Kind)
	case !IsURL(c.Scope) || !slices.Contains(scopeSchemes[c.Kind], Service(c.Scope)):
		return fmt.Errorf("the scope must be a URL starting with %s://", scopeSchemes[c.Kind][0])
	case scopeHasTraversal(c.Scope):
		return errors.New("the scope must not contain path traversal or backslashes")
	}
	if c.SignIn == Keys {
		if c.KeyID == "" {
			return errors.New("a key ID is required")
		}
		if c.Secret == "" {
			return errors.New("a secret is required")
		}
	}
	switch {
	case c.Kind == S3Compatible && c.Endpoint == "":
		return errors.New("an endpoint is required")
	case c.Kind == R2 && c.Account == "":
		return errors.New("an R2 account ID is required")
	case c.Kind == Azure && c.SignIn != ConnectionString && c.Account == "":
		return errors.New("a storage account is required")
	case c.SignIn == ConnectionString && c.Secret == "":
		return errors.New("a connection string is required")
	}
	return nil
}

// Extensions lists the DuckDB extensions the credential's secret needs:
// the AWS chain is provided by the aws extension, and Azure reads through
// its own extension rather than httpfs.
func (c Credential) Extensions() []string {
	if c.Kind == Azure {
		return []string{"azure"}
	}
	if c.SignIn == AWSChain {
		return []string{"httpfs", "aws"}
	}
	return []string{"httpfs"}
}

// SignsWith names the sign-in for the user.
func (c Credential) SignsWith() string {
	switch c.SignIn {
	case AWSChain:
		return "AWS chain"
	case Keys:
		if c.Kind == GCS {
			return "HMAC keys"
		}
		return "keys"
	case AzureCLI:
		return "Azure CLI"
	case ManagedIdentity:
		return "managed identity"
	case ConnectionString:
		return "connection string"
	}
	return string(c.SignIn)
}

// SecretName is the DuckDB secret's name. The dg_ prefix keeps a secret a
// user creates in a query from replacing one of the app's by accident.
func (c Credential) SecretName() string {
	var b strings.Builder
	b.WriteString("dg_")
	for _, r := range strings.ToLower(c.ID) {
		if r == '_' || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// SecretSQL is the temporary CREATE SECRET statement that loads the
// credential into a DuckDB connection. Chains skip validation so a
// connection still opens when the chain has no credentials yet; the error
// then comes from the read that needs them.
func (c Credential) SecretSQL() string {
	var opts []string
	add := func(name, value string) {
		opts = append(opts, name+" "+db.Literal(db.DuckDB, value))
	}
	addIf := func(name, value string) {
		if value != "" {
			add(name, value)
		}
	}
	keys := func() {
		add("KEY_ID", c.KeyID)
		add("SECRET", c.Secret)
	}
	switch c.Kind {
	case S3, S3Compatible:
		opts = append(opts, "TYPE s3")
		if c.SignIn == AWSChain {
			opts = append(opts, "PROVIDER credential_chain", "VALIDATION 'none'")
			add("SCOPE", c.Scope)
			addIf("PROFILE", c.Profile)
			addIf("REGION", c.Region)
			break
		}
		keys()
		if c.Kind == S3Compatible {
			add("ENDPOINT", c.Endpoint)
			if c.PathStyle {
				opts = append(opts, "URL_STYLE 'path'")
			}
			if c.NoTLS {
				opts = append(opts, "USE_SSL false")
			}
		}
		addIf("REGION", c.Region)
		add("SCOPE", c.Scope)
	case R2:
		opts = append(opts, "TYPE r2")
		keys()
		add("ACCOUNT_ID", c.Account)
		add("SCOPE", c.Scope)
	case GCS:
		opts = append(opts, "TYPE gcs")
		keys()
		add("SCOPE", c.Scope)
	case Azure:
		opts = append(opts, "TYPE azure")
		switch c.SignIn {
		case ConnectionString:
			add("CONNECTION_STRING", c.Secret)
		case AzureCLI:
			opts = append(opts, "PROVIDER credential_chain", "CHAIN 'cli'")
			add("ACCOUNT_NAME", c.Account)
		case ManagedIdentity:
			opts = append(opts, "PROVIDER credential_chain", "CHAIN 'managed_identity'")
			add("ACCOUNT_NAME", c.Account)
		}
		add("SCOPE", c.Scope)
	}
	return "CREATE OR REPLACE SECRET " + c.SecretName() + " (" + strings.Join(opts, ", ") + ")"
}

// lowerScheme folds the scheme before "://" to lower case while leaving
// the rest of the URL as written.
func lowerScheme(u string) string {
	i := strings.Index(u, "://")
	if i < 0 {
		return u
	}
	return strings.ToLower(u[:i]) + u[i:]
}

func fromHex(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

// unescapeLenient decodes valid %XX hex sequences in place and leaves
// malformed % sequences literal so a broken escape such as %zz cannot shield
// a later %2e%2e or %2f from decoding.
func unescapeLenient(s string) string {
	if !strings.ContainsRune(s, '%') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '%' && i+2 < len(s) {
			if hi, ok1 := fromHex(s[i+1]); ok1 {
				if lo, ok2 := fromHex(s[i+2]); ok2 {
					b.WriteByte(hi<<4 | lo)
					i += 3
					continue
				}
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func decodeLenient(s string) string {
	decoded := s
	for range 2 {
		next := unescapeLenient(decoded)
		if next == decoded {
			break
		}
		decoded = next
	}
	return decoded
}

// scopeHasTraversal reports whether a credential scope contains a backslash
// or a ".." path segment, literally or after lenient percent-decoding.
func scopeHasTraversal(scope string) bool {
	raw := WithoutQuery(scope)
	i := strings.Index(raw, "://")
	if i < 0 {
		return false
	}
	rest := raw[i+3:]
	decoded := decodeLenient(rest)
	if strings.ContainsRune(rest, '\\') || strings.ContainsRune(decoded, '\\') {
		return true
	}
	for _, seg := range strings.Split(decoded, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// URLCandidates returns the query-stripped, scheme-lowercased rawURL followed
// by any distinct normalized and bucket-escaping path interpretations. Callers
// evaluate every candidate and pick the strictest matching environment so path
// traversal cannot evade a credential's scope.
func URLCandidates(rawURL string) []string {
	raw := lowerScheme(WithoutQuery(rawURL))
	candidates := []string{raw}
	add := func(u string) {
		if u != "" && !slices.Contains(candidates, u) {
			candidates = append(candidates, u)
		}
	}
	i := strings.Index(raw, "://")
	if i < 0 {
		return candidates
	}
	scheme := raw[:i]
	rest := raw[i+3:]
	decoded := strings.ReplaceAll(decodeLenient(rest), `\`, "/")
	slash := strings.IndexByte(decoded, '/')
	if slash < 0 {
		add(scheme + "://" + decoded)
		return candidates
	}
	authority := decoded[:slash]
	decodedPath := decoded[slash:]
	hasDirSuffix := strings.HasSuffix(decodedPath, "/") || strings.HasSuffix(decodedPath, "/.") || strings.HasSuffix(decodedPath, "/..")
	normPath := path.Clean(decodedPath)
	if normPath != "/" && hasDirSuffix {
		normPath += "/"
	}
	add(scheme + "://" + authority + normPath)

	depth := 0
	escapesBucket := false
	for _, seg := range strings.Split(decodedPath, "/") {
		switch seg {
		case "", ".":
		case "..":
			depth--
			if depth < 0 {
				escapesBucket = true
			}
		default:
			depth++
		}
	}
	if escapesBucket {
		escaped := path.Clean("/" + authority + decodedPath)
		if escaped != "/" && hasDirSuffix {
			escaped += "/"
		}
		if trimmed := strings.TrimPrefix(escaped, "/"); trimmed != "" {
			add(scheme + "://" + trimmed)
		}
	}
	return candidates
}

func signerMatch(creds []Credential, u string) int {
	best := -1
	for i, c := range creds {
		if IsURL(c.Scope) && strings.HasPrefix(u, lowerScheme(c.Scope)) && (best < 0 || len(c.Scope) > len(creds[best].Scope)) {
			best = i
		}
	}
	return best
}

// Signer returns the credential whose scope is the longest prefix of url
// across all URLCandidates(url), choosing the match with the strictest
// environment (Production > Staging > Development) and breaking ties in favor
// of the raw URL. Schemes are compared case-insensitively while distinct
// schemes stay separate, so an s3a:// URL is not signed by an s3:// scope.
func Signer(creds []Credential, url string) (*Credential, bool) {
	best := -1
	bestRank := 0
	for _, cand := range URLCandidates(url) {
		i := signerMatch(creds, cand)
		if i < 0 {
			continue
		}
		rank := creds[i].Env.Rank()
		if best < 0 || rank > bestRank {
			best = i
			bestRank = rank
		}
	}
	if best < 0 {
		return nil, false
	}
	return &creds[best], true
}

// Overlaps names the other credentials whose scope contains c's or lies
// inside it, so the form can warn that one of them signs some URLs. Scopes
// are compared with lower-cased schemes, as Signer does.
func Overlaps(creds []Credential, c Credential) []string {
	if !IsURL(c.Scope) {
		return nil
	}
	scope := lowerScheme(c.Scope)
	var names []string
	for _, o := range creds {
		if o.ID == c.ID || !IsURL(o.Scope) {
			continue
		}
		other := lowerScheme(o.Scope)
		if strings.HasPrefix(scope, other) || strings.HasPrefix(other, scope) {
			names = append(names, o.Name)
		}
	}
	return names
}
