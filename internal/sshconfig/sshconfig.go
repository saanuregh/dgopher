// Package sshconfig reads the user's OpenSSH client config (~/.ssh/config)
// so a connection can name a Host alias. It never runs anything the file
// names: ProxyCommand is only reported, and Match exec blocks are dropped
// before parsing. /etc/ssh/ssh_config is not read.
package sshconfig

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	osuser "os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kevinburke/ssh_config"
)

// Host is one alias of the file, resolved as OpenSSH would: the first value
// of each keyword across all blocks that match the alias wins.
type Host struct {
	Alias, HostName, User string
	Port                  int      // 0 when the file gives none
	IdentityFile          string   // first readable file, tokens and ~ expanded; "" when none
	Jumps                 []string // ProxyJump hops as [user@]host[:port], each alias among them resolved through the file again
	ProxyCommand          bool     // the entry sets ProxyCommand (never run by DGopher)
}

// File is one parsed config file. It does not change after Load, so it is
// safe for concurrent use.
type File struct {
	path    string
	err     error
	exists  bool
	skipped bool
	config  *ssh_config.Config
	aliases []string
	modTime time.Time
	size    int64
}

var (
	defaultMu   sync.Mutex
	defaultFile *File
)

// Default returns ~/.ssh/config of os.UserHomeDir, read again when its
// modification time or size changes.
func Default() *File {
	home, err := os.UserHomeDir()
	if err != nil {
		return &File{err: fmt.Errorf("find the home folder for the SSH config: %w", err)}
	}
	path := filepath.Join(home, ".ssh", "config")
	defaultMu.Lock()
	defer defaultMu.Unlock()
	if f := defaultFile; f != nil && f.path == path {
		info, statErr := os.Stat(path)
		switch {
		case statErr == nil && f.exists && info.ModTime().Equal(f.modTime) && info.Size() == f.size:
			return f
		case errors.Is(statErr, fs.ErrNotExist) && !f.exists && f.err == nil:
			return f
		}
	}
	defaultFile = Load(path)
	return defaultFile
}

// Load reads and parses the config file at path. A missing file is not an
// error: it simply has no aliases.
func Load(path string) *File {
	f := &File{path: path}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return f
	}
	if err != nil {
		f.err = fmt.Errorf("read SSH config %s: %w", path, err)
		return f
	}
	f.exists, f.modTime, f.size = true, info.ModTime(), info.Size()
	if !info.Mode().IsRegular() {
		f.err = fmt.Errorf("read SSH config %s: not a regular file", path)
		return f
	}
	text, err := os.ReadFile(path)
	if err != nil {
		f.err = fmt.Errorf("read SSH config %s: %w", path, err)
		return f
	}
	text, f.skipped = readable(text, 0, &includeBudget{})
	config, err := ssh_config.DecodeBytes(text)
	if err != nil {
		f.err = fmt.Errorf("parse SSH config %s: %w", path, err)
		return f
	}
	f.config = config
	f.aliases = aliasNames(config)
	return f
}

// Err says why the file could not be read or parsed; nil for a missing file.
func (f *File) Err() error { return f.err }

// Exists reports whether the file is there, readable or not.
func (f *File) Exists() bool { return f.exists }

// SkippedMatch reports whether a Match block was left out: one with a
// criterion other than host or all, as exec, which is never run.
func (f *File) SkippedMatch() bool { return f.skipped }

// Aliases returns every Host name that is not a pattern, in file order,
// resolved.
// Each is resolved as it is asked for, so a key file made since counts.
func (f *File) Aliases() []Host {
	hosts := make([]Host, 0, len(f.aliases))
	for _, name := range f.aliases {
		hosts = append(hosts, f.resolve(name, true))
	}
	return hosts
}

// HasAliases reports whether the file names a host that is not a
// pattern, without resolving any.
func (f *File) HasAliases() bool { return len(f.aliases) > 0 }

// Resolve resolves name; ok only when name is one of the file's aliases.
func (f *File) Resolve(name string) (Host, bool) {
	if !f.isAlias(name) {
		return Host{}, false
	}
	return f.resolve(name, true), true
}

func (f *File) isAlias(name string) bool { return slices.Contains(f.aliases, name) }

func (f *File) get(name, key string) string {
	v, _ := f.config.Get(name, key)
	return v
}

func (f *File) resolve(name string, withJumps bool) Host {
	h := Host{Alias: name, User: f.get(name, "User")}
	h.Port, _ = strconv.Atoi(f.get(name, "Port"))
	h.HostName = name
	if v := f.get(name, "HostName"); v != "" {
		h.HostName = expand(v, map[byte]string{'h': name})
	}
	if pc := f.get(name, "ProxyCommand"); pc != "" && !strings.EqualFold(pc, "none") {
		h.ProxyCommand = true
	}
	h.IdentityFile = f.identityFile(name, h)
	if withJumps {
		var jumpProxy bool
		h.Jumps, jumpProxy = f.jumps(name, 0)
		// A jump host reached through ProxyCommand cannot be reached
		// without it either.
		h.ProxyCommand = h.ProxyCommand || jumpProxy
	}
	return h
}

func (f *File) identityFile(name string, h Host) string {
	files, _ := f.config.GetAll(name, "IdentityFile")
	if len(files) == 0 {
		return ""
	}
	home, _ := os.UserHomeDir()
	local := localUser()
	remote := h.User
	if remote == "" {
		remote = local
	}
	port := "22"
	if h.Port != 0 {
		port = strconv.Itoa(h.Port)
	}
	tokens := map[byte]string{'h': h.HostName, 'u': local, 'r': remote, 'p': port, 'd': home}
	for _, file := range files {
		if strings.EqualFold(file, "none") {
			continue
		}
		if file == "~" || strings.HasPrefix(file, "~/") {
			file = home + file[1:]
		}
		file = filepath.Clean(expand(file, tokens))
		if readableFile(file) {
			return file
		}
	}
	return ""
}

func readableFile(path string) bool {
	r, err := os.Open(path)
	if err != nil {
		return false
	}
	defer r.Close()
	info, err := r.Stat()
	return err == nil && info.Mode().IsRegular()
}

// maxJumpDepth is how deep a chain of ProxyJump hosts is followed; a
// loop stops there.
const maxJumpDepth = 8

// jumps resolves ProxyJump, as OpenSSH chains it: a hop naming an alias
// becomes that alias's user@hostname:port, after the hops of its own
// ProxyJump, depth levels down; proxyCommand reports whether a hop needs
// ProxyCommand, which DGopher does not run.
func (f *File) jumps(name string, depth int) (hops []string, proxyCommand bool) {
	spec := strings.TrimSpace(f.get(name, "ProxyJump"))
	if spec == "" || strings.EqualFold(spec, "none") {
		return nil, false
	}
	for _, hop := range strings.Split(spec, ",") {
		hop = strings.TrimSpace(hop)
		if hop == "" {
			continue
		}
		user, host, port := splitHop(hop)
		if host != name && f.isAlias(host) {
			if depth < maxJumpDepth {
				before, proxy := f.jumps(host, depth+1)
				hops, proxyCommand = append(hops, before...), proxyCommand || proxy
			}
			resolved := f.resolve(host, false)
			proxyCommand = proxyCommand || resolved.ProxyCommand
			host = resolved.HostName
			if user == "" {
				user = resolved.User
			}
			if port == "" && resolved.Port != 0 {
				port = strconv.Itoa(resolved.Port)
			}
		}
		hop = host
		if user != "" {
			hop = user + "@" + hop
		}
		if port != "" {
			hop += ":" + port
		}
		hops = append(hops, hop)
	}
	return hops, proxyCommand
}

func splitHop(hop string) (user, host, port string) {
	host = strings.TrimPrefix(hop, "ssh://")
	if i := strings.LastIndex(host, "@"); i >= 0 {
		user, host = host[:i], host[i+1:]
	}
	if strings.HasPrefix(host, "[") {
		if end := strings.Index(host, "]"); end > 0 {
			rest := host[end+1:]
			host = host[1:end]
			port = strings.TrimPrefix(rest, ":")
		}
		return user, host, port
	}
	if i := strings.LastIndex(host, ":"); i >= 0 && strings.Count(host, ":") == 1 {
		host, port = host[:i], host[i+1:]
	}
	return user, host, port
}

// expand replaces OpenSSH %-tokens; %% is a literal %, and an unknown token
// is kept as written.
func expand(s string, tokens map[byte]string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '%' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		if s[i] == '%' {
			b.WriteByte('%')
		} else if v, ok := tokens[s[i]]; ok {
			b.WriteString(v)
		} else {
			b.WriteByte('%')
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func localUser() string {
	if u, err := osuser.Current(); err == nil {
		name := u.Username
		if i := strings.LastIndex(name, `\`); i >= 0 {
			name = name[i+1:]
		}
		return name
	}
	if name := os.Getenv("USER"); name != "" {
		return name
	}
	return os.Getenv("USERNAME")
}

const (
	// maxIncludeDepth is how deep Include lines are followed; a loop stops
	// there.
	maxIncludeDepth = 8
	// maxIncludeFiles and maxIncludeBytes bound Include expansion across
	// all included files.
	maxIncludeFiles = 64
	maxIncludeBytes = 1 << 20
)

type includeBudget struct {
	files int
	bytes int
}

func readIncluded(path string, budget *includeBudget) ([]byte, bool) {
	if budget.files >= maxIncludeFiles || budget.bytes >= maxIncludeBytes {
		return nil, false
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	rem := maxIncludeBytes - budget.bytes
	if info.Size() > int64(rem) {
		return nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(rem)+1))
	if err != nil || len(data) > rem {
		return nil, false
	}
	budget.files++
	budget.bytes += len(data)
	return data, true
}

// readable is text as the library can read it: each Include line replaced
// by the files it names, read the same way, and each Match block with a
// criterion other than host or all blanked, from its Match line to the next
// Host or Match line, as the library refuses the whole file on one, and
// exec is never run. skipped reports whether a block was blanked. An
// included file's lines stand where its Include line was, as OpenSSH reads
// them.
func readable(text []byte, depth int, budget *includeBudget) (out []byte, skipped bool) {
	lines := bytes.Split(text, []byte("\n"))
	var b bytes.Buffer
	inSkipped := false
	for i, line := range lines {
		keyword, rest := splitKeyword(string(line))
		switch keyword {
		case "host":
			inSkipped = false
		case "match":
			inSkipped = !readableMatch(rest)
			skipped = skipped || inSkipped
		case "include":
			if !inSkipped && depth < maxIncludeDepth {
				for _, path := range includedFiles(rest) {
					if budget.files >= maxIncludeFiles || budget.bytes >= maxIncludeBytes {
						break
					}
					inc, ok := readIncluded(path, budget)
					if !ok {
						continue
					}
					more, skippedThere := readable(inc, depth+1, budget)
					skipped = skipped || skippedThere
					b.Write(more)
					b.WriteByte('\n')
				}
			}
			line = nil
		}
		if inSkipped {
			line = nil
		}
		b.Write(line)
		if i < len(lines)-1 {
			b.WriteByte('\n')
		}
	}
	return b.Bytes(), skipped
}

// readableMatch reports whether the library reads a Match line's criteria:
// host patterns and all only.
func readableMatch(criteria string) bool {
	fields := strings.Fields(criteria)
	for i := 0; i < len(fields); i++ {
		switch strings.ToLower(fields[i]) {
		case "all":
		case "host":
			i++ // its patterns
		default:
			return false
		}
	}
	return len(fields) > 0
}

// includedFiles are the files an Include line's arguments name, in order.
func includedFiles(args string) []string {
	if i := strings.Index(args, " #"); i >= 0 {
		args = args[:i]
	}
	args = strings.TrimPrefix(strings.TrimSpace(args), "=")
	var paths []string
	for _, directive := range strings.Fields(args) {
		matches, _ := filepath.Glob(includePath(directive))
		paths = append(paths, matches...)
	}
	return paths
}

func splitKeyword(line string) (keyword, rest string) {
	line = strings.TrimSpace(line)
	end := strings.IndexAny(line, " \t=")
	if end < 0 {
		return strings.ToLower(line), ""
	}
	return strings.ToLower(line[:end]), line[end+1:]
}

// aliasNames lists the Host names that are not patterns, in file order.
func aliasNames(config *ssh_config.Config) []string {
	var names []string
	for _, host := range config.Hosts {
		// The implicit first block and Match blocks name no aliases.
		if !strings.HasPrefix(strings.TrimSpace(host.String()), "Host") {
			continue
		}
		for _, p := range host.Patterns {
			name := p.String()
			if !strings.ContainsAny(name, "*?!") && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	return names
}

// includePath is where an Include's file is, relative to os.UserHomeDir
// (falling back to os/user when UserHomeDir fails), matching Default and
// IdentityFile's ~ expansion.
func includePath(directive string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		if u, uerr := osuser.Current(); uerr == nil {
			home = u.HomeDir
		}
	}
	switch {
	case filepath.IsAbs(directive):
		return directive
	case strings.HasPrefix(directive, "~/"):
		return filepath.Join(home, directive[2:])
	default:
		return filepath.Join(home, ".ssh", directive)
	}
}
