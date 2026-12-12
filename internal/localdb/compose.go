package localdb

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/state"

	"go.yaml.in/yaml/v3"
)

// maxComposeSize is the largest compose file read.
const maxComposeSize = 2 << 20

// The compose file names Docker Compose looks for, in its order, and its
// override files, of which it reads the first that exists.
var (
	composeFiles  = []string{"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml"}
	overrideFiles = []string{"compose.override.yml", "compose.override.yaml", "docker-compose.override.yml", "docker-compose.override.yaml"}
)

// service is a compose service, its file and override merged, as far as
// finding its database needs.
type service struct {
	name, containerName, image string
	env                        map[string]string
	// published maps a port inside to the "host:port" it is published on.
	published map[int]string
	// hostNetwork is network_mode: host, portRange a range of ports.
	hostNetwork, portRange bool
}

// composeFinds are the rows of the services whose image is an engine's.
// One that publishes none of the engine's ports gives a note.
func composeFinds(file string, services []service) (found []Found, notes []string) {
	for _, s := range services {
		cfg, ok := db.Container{Image: s.image, Env: s.env, Published: s.published}.Config()
		switch {
		case !ok:
		case s.hostNetwork:
			notes = append(notes, "compose: "+s.name+" uses the host's network, so it publishes no fixed port")
		case cfg.Port == 0 && s.portRange:
			notes = append(notes, "compose: "+s.name+" publishes a range of ports, which is not read")
		case cfg.Port == 0:
			notes = append(notes, "compose: "+s.name+" publishes no fixed port")
		default:
			cfg.Name = s.name
			found = append(found, Found{Config: cfg, Sources: []Source{{Kind: Compose, File: file, Name: s.name}}})
		}
	}
	return found, notes
}

// readCompose reads the folder's compose file, merged with its override,
// variables taken from the folder's .env alone. file is "" when there is
// none.
func readCompose(dir string) (file string, services []service, notes []string) {
	file = firstExisting(dir, composeFiles)
	if file == "" {
		return "", nil, nil
	}
	vars := map[string]string{}
	if state.Contains(dir, ".env") {
		if entries, ok := readEnvFile(filepath.Join(dir, ".env")); ok {
			for _, e := range entries {
				vars[e.key] = e.value
			}
		}
	}
	r := composeReader{dir: dir, vars: vars}
	var order []string
	merged := map[string]*mergedService{}
	for _, name := range []string{file, firstExisting(dir, overrideFiles)} {
		if name == "" {
			continue
		}
		r.file = name
		for _, p := range r.readFile(name) {
			m, ok := merged[p.name]
			if !ok {
				m = &mergedService{env: map[string]*string{}}
				merged[p.name] = m
				order = append(order, p.name)
			}
			m.apply(p)
		}
	}
	for _, name := range order {
		services = append(services, r.resolve(name, merged[name]))
	}
	return file, services, r.notes
}

func firstExisting(dir string, names []string) string {
	for _, n := range names {
		if !state.Contains(dir, n) {
			continue
		}
		if info, err := os.Stat(filepath.Join(dir, n)); err == nil && info.Mode().IsRegular() {
			return n
		}
	}
	return ""
}

// rawService is the fields of a service that are read, kept as nodes for
// their !override and !reset tags.
type rawService struct {
	Image         yaml.Node `yaml:"image"`
	ContainerName yaml.Node `yaml:"container_name"`
	Environment   yaml.Node `yaml:"environment"`
	EnvFile       yaml.Node `yaml:"env_file"`
	Ports         yaml.Node `yaml:"ports"`
	NetworkMode   yaml.Node `yaml:"network_mode"`
}

// mode is how a file's field combines with the same field before it.
type mode int

const (
	absent  mode = iota
	combine      // merged by key or appended
	replace      // !override, or a single value
	reset        // !reset
)

func modeOf(n *yaml.Node) mode {
	switch {
	case n.Kind == 0:
		return absent
	case n.Tag == "!reset":
		return reset
	case n.Tag == "!override":
		return replace
	}
	return combine
}

// servicePart is one file's view of a service.
type servicePart struct {
	name                            string
	image, containerName, network   *string
	envMode, envFileMode, portsMode mode
	env                             map[string]*string // nil: set without a value
	envFiles                        []envFileRef
	ports                           []publish
	portRange                       bool
}

type envFileRef struct {
	path     string
	required bool
}

// publish is one port entry: a port inside on "host:port".
type publish struct {
	inside int
	at     string
}

// mergedService is a service's parts merged as Compose merges files.
type mergedService struct {
	image, containerName, network string
	env                           map[string]*string
	envFiles                      []envFileRef
	ports                         []publish
	portRange                     bool
}

func (m *mergedService) apply(p servicePart) {
	for _, f := range []struct{ to, from *string }{{&m.image, p.image}, {&m.containerName, p.containerName}, {&m.network, p.network}} {
		if f.from != nil {
			*f.to = *f.from
		}
	}
	switch p.envMode {
	case reset, replace:
		m.env = map[string]*string{}
		fallthrough
	case combine:
		for k, v := range p.env {
			m.env[k] = v
		}
	}
	switch p.envFileMode {
	case reset, replace:
		m.envFiles = nil
		fallthrough
	case combine:
		m.envFiles = append(m.envFiles, p.envFiles...)
	}
	switch p.portsMode {
	case reset, replace:
		m.ports, m.portRange = nil, false
		fallthrough
	case combine:
		m.ports = append(m.ports, p.ports...)
		m.portRange = m.portRange || p.portRange
	}
}

// composeReader reads a project's compose files, interpolating values
// from vars, and notes what it cannot read.
type composeReader struct {
	dir, file string
	vars      map[string]string
	notes     []string
}

// value is a scalar's text, interpolated.
func (r *composeReader) value(n *yaml.Node) string {
	v, missing := interpolate(deref(n).Value, func(k string) (string, bool) { v, ok := r.vars[k]; return v, ok })
	for _, name := range missing {
		r.notes = append(r.notes, r.file+": "+name+" is not set")
	}
	return v
}

func deref(n *yaml.Node) *yaml.Node {
	for n.Kind == yaml.AliasNode && n.Alias != nil {
		n = n.Alias
	}
	return n
}

// yamlLine is the line number a YAML error names: the error itself may
// quote a value of the file.
var yamlLine = regexp.MustCompile(`line (\d+)`)

func (r *composeReader) readFile(name string) []servicePart {
	f, err := os.Open(filepath.Join(r.dir, name))
	if err != nil {
		r.notes = append(r.notes, name+": could not be read")
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, maxComposeSize+1))
	f.Close()
	if err != nil {
		r.notes = append(r.notes, name+": could not be read")
		return nil
	}
	if len(data) > maxComposeSize {
		r.notes = append(r.notes, name+" is over 2 MiB, so it is not read")
		return nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		note := name + ": not valid YAML"
		if m := yamlLine.FindStringSubmatch(err.Error()); m != nil {
			note += " at line " + m[1]
		}
		r.notes = append(r.notes, note)
		return nil
	}
	if len(doc.Content) == 0 {
		return nil
	}
	root := deref(doc.Content[0])
	var services *yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "services" {
			services = deref(root.Content[i+1])
		}
	}
	if services == nil || services.Kind != yaml.MappingNode {
		return nil
	}
	var parts []servicePart
	for i := 0; i+1 < len(services.Content); i += 2 {
		name, node := services.Content[i].Value, deref(services.Content[i+1])
		var raw rawService
		if node.Kind != yaml.MappingNode || node.Decode(&raw) != nil {
			r.notes = append(r.notes, "compose: "+name+" at line "+strconv.Itoa(node.Line)+" is not understood")
			continue
		}
		parts = append(parts, r.part(name, &raw))
	}
	return parts
}

func (r *composeReader) part(name string, raw *rawService) servicePart {
	p := servicePart{name: name, envMode: modeOf(&raw.Environment), envFileMode: modeOf(&raw.EnvFile), portsMode: modeOf(&raw.Ports)}
	scalar := func(n *yaml.Node) *string {
		if modeOf(n) == absent {
			return nil
		}
		v := ""
		if modeOf(n) != reset {
			v = r.value(n)
		}
		return &v
	}
	p.image, p.containerName, p.network = scalar(&raw.Image), scalar(&raw.ContainerName), scalar(&raw.NetworkMode)
	if p.envMode != reset {
		p.env = r.environment(deref(&raw.Environment))
	}
	if p.envFileMode != reset {
		p.envFiles = r.envFiles(name, deref(&raw.EnvFile))
	}
	if p.portsMode != reset {
		p.ports, p.portRange = r.ports(deref(&raw.Ports))
	}
	return p
}

// environment reads a map or a KEY=VALUE list; a key with no value is
// taken from the shell's environment by Compose, so it is unset here.
func (r *composeReader) environment(n *yaml.Node) map[string]*string {
	env := map[string]*string{}
	switch n.Kind {
	case yaml.MappingNode:
		var m map[string]yaml.Node
		if n.Decode(&m) != nil {
			return env
		}
		for k, v := range m {
			if v.Kind == yaml.ScalarNode && v.ShortTag() != "!!null" {
				s := r.value(&v)
				env[k] = &s
			} else {
				env[k] = nil
			}
		}
	case yaml.SequenceNode:
		for _, item := range n.Content {
			k, v, ok := strings.Cut(r.value(item), "=")
			if ok {
				env[k] = &v
			} else {
				env[k] = nil
			}
		}
	}
	return env
}

// envFiles reads env_file as a path, a list of paths, or of {path,
// required}.
func (r *composeReader) envFiles(name string, n *yaml.Node) []envFileRef {
	items := []*yaml.Node{n}
	if n.Kind == yaml.SequenceNode {
		items = n.Content
	}
	var refs []envFileRef
	for _, item := range items {
		item = deref(item)
		ref := envFileRef{required: true}
		switch item.Kind {
		case yaml.ScalarNode:
			ref.path = r.value(item)
		case yaml.MappingNode:
			var long struct {
				Path     yaml.Node `yaml:"path"`
				Required *bool     `yaml:"required"`
			}
			if item.Decode(&long) != nil {
				continue
			}
			ref.path = r.value(&long.Path)
			if long.Required != nil {
				ref.required = *long.Required
			}
		default:
			continue
		}
		if ref.path == "" {
			continue
		}
		if !filepath.IsLocal(filepath.FromSlash(ref.path)) || !state.Contains(r.dir, ref.path) {
			r.notes = append(r.notes, "compose: "+name+" names an env_file outside the project folder, which is not read")
			continue
		}
		refs = append(refs, ref)
	}
	return refs
}

// ports reads the short and long forms of ports; UDP ports, unpublished
// ones and ranges are left out, a range noted.
func (r *composeReader) ports(n *yaml.Node) (out []publish, hasRange bool) {
	if n.Kind != yaml.SequenceNode {
		return nil, false
	}
	for _, item := range n.Content {
		item = deref(item)
		var ip, hostPort, inside, protocol string
		switch item.Kind {
		case yaml.ScalarNode:
			ip, hostPort, inside, protocol = splitShortPort(r.value(item))
		case yaml.MappingNode:
			var long struct {
				Target    yaml.Node `yaml:"target"`
				Published yaml.Node `yaml:"published"`
				HostIP    yaml.Node `yaml:"host_ip"`
				Protocol  yaml.Node `yaml:"protocol"`
			}
			if item.Decode(&long) != nil {
				continue
			}
			ip, hostPort, inside, protocol = r.value(&long.HostIP), r.value(&long.Published), r.value(&long.Target), r.value(&long.Protocol)
		default:
			continue
		}
		if protocol != "" && !strings.EqualFold(protocol, "tcp") {
			continue
		}
		if strings.Contains(hostPort, "-") || strings.Contains(inside, "-") {
			hasRange = true
			continue
		}
		in, err1 := strconv.Atoi(inside)
		hp, err2 := strconv.Atoi(hostPort)
		if err1 != nil || err2 != nil || hp <= 0 {
			continue
		}
		out = append(out, publish{inside: in, at: net.JoinHostPort(publishedHost(ip), strconv.Itoa(hp))})
	}
	return out, hasRange
}

// splitShortPort splits [[IP:]HOST_PORT:]PORT[/PROTOCOL], the IP an IPv6
// one in brackets or not.
func splitShortPort(s string) (ip, hostPort, inside, protocol string) {
	s = strings.TrimSpace(s)
	if slash := strings.LastIndexByte(s, '/'); slash >= 0 {
		s, protocol = s[:slash], s[slash+1:]
	}
	if strings.HasPrefix(s, "[") {
		end := strings.IndexByte(s, ']')
		if end < 0 {
			return "", "", "", protocol
		}
		ip, s = s[1:end], strings.TrimPrefix(s[end+1:], ":")
	}
	parts := strings.Split(s, ":")
	switch {
	case len(parts) == 1:
		return ip, "", parts[0], protocol
	case len(parts) == 2:
		return ip, parts[0], parts[1], protocol
	}
	n := len(parts)
	return strings.Join(parts[:n-2], ":"), parts[n-2], parts[n-1], protocol
}

// publishedHost is how this computer reaches a port published on ip:
// every address and loopback are localhost.
func publishedHost(ip string) string {
	if ip == "" || ip == "0.0.0.0" || ip == "::" || db.IsLocalHost(ip) {
		return "localhost"
	}
	return ip
}

// resolve is a merged service's values: its environment over its
// env_files', and its first published address of each port.
func (r *composeReader) resolve(name string, m *mergedService) service {
	s := service{name: name, containerName: m.containerName, image: m.image, env: map[string]string{},
		published: map[int]string{}, hostNetwork: m.network == "host", portRange: m.portRange}
	for _, ref := range m.envFiles {
		path := filepath.Join(r.dir, filepath.FromSlash(ref.path))
		entries, ok := readEnvFile(path)
		if !ok {
			r.notes = append(r.notes, "compose: "+name+" names an env_file over 1 MiB, which is not read")
			continue
		}
		if entries == nil && ref.required {
			if _, err := os.Stat(path); err != nil {
				r.notes = append(r.notes, "compose: "+name+" names an env_file that is missing")
			}
		}
		for _, e := range entries {
			s.env[e.key] = e.value
		}
	}
	for k, v := range m.env {
		if v == nil {
			delete(s.env, k)
		} else {
			s.env[k] = *v
		}
	}
	for _, p := range m.ports {
		if _, ok := s.published[p.inside]; !ok {
			s.published[p.inside] = p.at
		}
	}
	return s
}
