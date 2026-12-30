// Package profile keeps facts that many projects repeat, such as a company's
// name and address, in one file and writes them into each project as JSON.
//
// Profiles are not secrets: they end up in legal notices and invoices, and
// the generated file is committed. This package therefore never touches
// bindings or a secret backend.
//
//	version: 1
//	profiles:
//	  acme:
//	    name: Acme Example Ltd
//	    street: 1 Example Street
//	    city: {de: Musterstadt, en: Exampletown}
//	    former:
//	      - {until: "2026-01-31", find: ["9 Old Road"]}
//
// The fields are up to the team. Every value is a string, or a map or list
// of strings. `former` holds earlier values, for finding leftovers; it is
// never written into a project. Other keys next to `profiles` are ignored, so
// the file can carry data for a team's own scripts.
package profile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/nema-im/tacet/internal/fsutil"
)

// FileNames are looked up in the tacet directory (~/.config/tacet), in this order.
var FileNames = []string{"profiles.yml", "profiles.json"}

// Former is the field that stays out of the generated file.
const Former = "former"

// Profile is one set of facts.
type Profile map[string]any

// File is the content of the profiles file.
type File struct {
	Version  int                `yaml:"version"`
	Profiles map[string]Profile `yaml:"profiles"`

	Path string `yaml:"-"`
}

// Find returns the profiles file to use: $TACET_PROFILES, else profiles.yml
// or profiles.json in the tacet directory. "" means there is none.
func Find(tacetHome string) string {
	if p := os.Getenv("TACET_PROFILES"); p != "" {
		return p
	}
	for _, n := range FileNames {
		p := filepath.Join(tacetHome, n)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// Parse decodes and checks a profiles file, YAML or JSON.
func Parse(data []byte) (*File, error) {
	var f File
	if err := yaml.Unmarshal(data, &f); err != nil {
		return nil, err
	}
	if f.Version != 1 {
		return nil, fmt.Errorf("unsupported profiles version %d (this tacet understands version 1)", f.Version)
	}
	if len(f.Profiles) == 0 {
		return nil, errors.New("no profiles")
	}
	for name, p := range f.Profiles {
		if len(p) == 0 {
			return nil, fmt.Errorf("profile %q is empty", name)
		}
		for k, v := range p {
			if err := checkValue(name+"."+k, v); err != nil {
				return nil, err
			}
		}
	}
	return &f, nil
}

// checkValue allows strings only: an unquoted postcode or date would
// otherwise turn into a number or a timestamp on its way to the JSON file.
func checkValue(at string, v any) error {
	switch v := v.(type) {
	case string:
		return nil
	case []any:
		for i, e := range v {
			if err := checkValue(fmt.Sprintf("%s[%d]", at, i), e); err != nil {
				return err
			}
		}
		return nil
	case Profile: // yaml gives nested maps the type of the outer one
		return checkValue(at, map[string]any(v))
	case map[string]any:
		for k, e := range v {
			if err := checkValue(at+"."+k, e); err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("%s: not a string; put the value in quotes", at)
}

// Load reads the profiles at path.
func Load(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	f, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	f.Path = path
	return f, nil
}

// Names returns the profile names in sorted order.
func (f *File) Names() []string {
	names := make([]string, 0, len(f.Profiles))
	for n := range f.Profiles {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Get returns the profile called name.
func (f *File) Get(name string) (Profile, error) {
	if p, ok := f.Profiles[name]; ok {
		return p, nil
	}
	return nil, fmt.Errorf("no profile %q in %s (have %s)", name, f.Path, strings.Join(f.Names(), ", "))
}

// Render returns the JSON written into a project: every field except
// `former`, keys sorted, so the same facts always give the same bytes.
func (p Profile) Render() ([]byte, error) {
	out := make(map[string]any, len(p))
	for k, v := range p {
		if k != Former {
			out[k] = v
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// State compares a generated file with its profile.
type State int

const (
	Current State = iota
	Missing
	Outdated
)

// Check reports whether the file at path holds exactly p.
func (p Profile) Check(path string) (State, error) {
	want, err := p.Render()
	if err != nil {
		return Outdated, err
	}
	got, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Missing, nil
	}
	if err != nil {
		return Outdated, err
	}
	// git may check the file out with CRLF on Windows
	if !bytes.Equal(bytes.ReplaceAll(got, []byte("\r\n"), []byte("\n")), want) {
		return Outdated, nil
	}
	return Current, nil
}

// Sync writes p to path unless the file is current, and reports whether it
// wrote.
func (p Profile) Sync(path string) (bool, error) {
	st, err := p.Check(path)
	if err != nil || st == Current {
		return false, err
	}
	data, err := p.Render()
	if err != nil {
		return false, err
	}
	// The project's own directory, so not with the private mode
	// WriteFileAtomic uses for tacet's files.
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	return true, fsutil.WriteFileAtomic(path, data, 0o644)
}

// skipDirs never hold a project of their own. Hidden directories are
// skipped as well.
var skipDirs = map[string]bool{"node_modules": true, "vendor": true, "dist": true, "build": true, "Pods": true, "__pycache__": true}

// FindFiles returns every file called name below root, sorted. Directories
// that cannot be read are reported to warn and skipped.
func FindFiles(root, name string, warn io.Writer) ([]string, error) {
	if _, err := os.ReadDir(root); err != nil {
		return nil, err
	}
	var found []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			fmt.Fprintf(warn, "skipped: %v\n", err)
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if path != root && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() == name {
			found = append(found, path)
		}
		return nil
	})
	return found, err
}
