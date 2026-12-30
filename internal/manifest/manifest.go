// Package manifest reads tacet.yml, the file in a repository that declares
// which secrets the project needs. It names secrets only; where their values
// live is decided by the bindings, never by the manifest.
package manifest

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// FileName is the name tacet looks for when no manifest path is given.
const FileName = "tacet.yml"

// Version is the manifest format this build understands.
const Version = 1

// Secret describes one required (or optional) secret.
type Secret struct {
	Optional    bool   `yaml:"optional,omitempty"`
	Description string `yaml:"description,omitempty"`
	// Stages limits the secret to these stages, e.g. [ci] for a token only
	// the build needs. Empty means every stage.
	Stages []string `yaml:"stages,omitempty,flow"`
}

// In reports whether the secret applies to stage.
func (s *Secret) In(stage string) bool {
	if len(s.Stages) == 0 {
		return true
	}
	for _, st := range s.Stages {
		if st == stage {
			return true
		}
	}
	return false
}

// Profile says which shared profile the project uses and which file
// `tacet profile sync` writes it to, relative to the manifest.
type Profile struct {
	Use   string `yaml:"use"`
	Write string `yaml:"write"`
}

func (p *Profile) check() error {
	p.Use, p.Write = strings.TrimSpace(p.Use), strings.TrimSpace(p.Write)
	if p.Use == "" || p.Write == "" {
		return errors.New("profile needs use (the profile's name) and write (the file to generate)")
	}
	if strings.Contains(p.Write, `\`) || !filepath.IsLocal(filepath.FromSlash(p.Write)) {
		return fmt.Errorf("profile: write %q must be a path inside the project, with forward slashes", p.Write)
	}
	if !strings.HasSuffix(p.Write, ".json") {
		return fmt.Errorf("profile: write %q must end in .json", p.Write)
	}
	return nil
}

// Manifest is the parsed content of tacet.yml.
type Manifest struct {
	Version int                `yaml:"version"`
	Project string             `yaml:"project"`
	Secrets map[string]*Secret `yaml:"secrets"`
	Profile *Profile           `yaml:"profile,omitempty"`

	// Path is the file the manifest was loaded from, if any.
	Path string `yaml:"-"`
}

var keyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ValidKey reports whether k can be used as an environment variable name.
func ValidKey(k string) bool { return keyRe.MatchString(k) }

// Parse decodes and validates a manifest.
func Parse(data []byte) (*Manifest, error) {
	var m Manifest
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("manifest is empty")
		}
		return nil, err
	}
	if m.Version != Version {
		return nil, fmt.Errorf("unsupported manifest version %d (this tacet understands version %d)", m.Version, Version)
	}
	m.Project = strings.TrimSpace(m.Project)
	if m.Project == "" {
		return nil, errors.New("manifest has no project")
	}
	if m.Secrets == nil {
		m.Secrets = map[string]*Secret{}
	}
	for k, s := range m.Secrets {
		if !ValidKey(k) {
			return nil, fmt.Errorf("invalid secret name %q: use letters, digits and _ and do not start with a digit", k)
		}
		if s == nil {
			m.Secrets[k] = &Secret{}
		}
	}
	if m.Profile != nil {
		if err := m.Profile.check(); err != nil {
			return nil, err
		}
	}
	return &m, nil
}

// Load reads and parses the manifest at path.
func Load(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	m, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	m.Path = path
	return m, nil
}

// Find walks up from dir to the first directory containing tacet.yml.
func Find(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for {
		p := filepath.Join(dir, FileName)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no %s found here or in a parent directory (create one with `tacet init`)", FileName)
		}
		dir = parent
	}
}

// ProfilePath is the file the project's profile is written to; "" when the
// manifest names no profile.
func (m *Manifest) ProfilePath() string {
	if m.Profile == nil {
		return ""
	}
	return filepath.Join(filepath.Dir(m.Path), filepath.FromSlash(m.Profile.Write))
}

// Keys returns the secret names in sorted order.
func (m *Manifest) Keys() []string {
	keys := make([]string, 0, len(m.Secrets))
	for k := range m.Secrets {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// KeysFor returns the sorted names of the secrets that apply to stage.
func (m *Manifest) KeysFor(stage string) []string {
	var keys []string
	for _, k := range m.Keys() {
		if m.Secrets[k].In(stage) {
			keys = append(keys, k)
		}
	}
	return keys
}

// Marshal renders the manifest as YAML.
func (m *Manifest) Marshal() ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(m); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// AddToFile adds key to the secrets of the manifest at path, keeping the
// file's comments and order. A key that is already there is left alone.
func AddToFile(path, key string, s Secret) error {
	if !ValidKey(key) {
		return fmt.Errorf("invalid secret name %q", key)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("%s: not a manifest", path)
	}
	root := doc.Content[0]
	var secrets *yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "secrets" {
			secrets = root.Content[i+1]
		}
	}
	if secrets == nil {
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "secrets"}, &yaml.Node{Kind: yaml.MappingNode})
		secrets = root.Content[len(root.Content)-1]
	}
	if secrets.Kind != yaml.MappingNode {
		// `secrets:` with nothing after it
		*secrets = yaml.Node{Kind: yaml.MappingNode}
	}
	for i := 0; i < len(secrets.Content); i += 2 {
		if secrets.Content[i].Value == key {
			return nil
		}
	}
	var val yaml.Node
	if err := val.Encode(&s); err != nil {
		return err
	}
	if len(val.Content) == 0 {
		val = yaml.Node{Kind: yaml.MappingNode, Style: yaml.FlowStyle}
	}
	secrets.Content = append(secrets.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, &val)
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	if _, err := Parse(buf.Bytes()); err != nil {
		return fmt.Errorf("%s: adding %s would break the manifest: %w", path, key, err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), fi.Mode().Perm())
}
