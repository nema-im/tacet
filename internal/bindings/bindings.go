// Package bindings maps the secrets a manifest names to references in a
// backend, per project and stage. The layout of a backend (vaults, items,
// paths) is never derived by tacet: every reference is chosen by the user.
package bindings

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"

	"go.yaml.in/yaml/v3"

	"github.com/nema-im/tacet/internal/fsutil"
)

// Version is the bindings format this build understands.
const Version = 1

// File is the content of bindings.yml:
//
//	version: 1
//	projects:
//	  nema/slack:
//	    prod:
//	      GITLAB_TOKEN: local://shared/gitlab-token
type File struct {
	Version  int                                     `yaml:"version"`
	Projects map[string]map[string]map[string]string `yaml:"projects"`

	path string
	perm os.FileMode
}

// Load reads the bindings file at path. A missing file is an empty set.
func Load(path string) (*File, error) {
	f := &File{Version: Version, path: path, perm: 0o600}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(f); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if f.Version == 0 {
		f.Version = Version
	}
	if f.Version != Version {
		return nil, fmt.Errorf("%s: unsupported bindings version %d", path, f.Version)
	}
	f.path = path
	f.perm = 0o600
	return f, nil
}

// Path is the file these bindings are saved to.
func (f *File) Path() string { return f.path }

// Get returns the reference bound to key in project and stage.
func (f *File) Get(project, stage, key string) (string, bool) {
	ref, ok := f.Projects[project][stage][key]
	return ref, ok && ref != ""
}

// Set binds key in project and stage to ref.
func (f *File) Set(project, stage, key, ref string) {
	if f.Projects == nil {
		f.Projects = map[string]map[string]map[string]string{}
	}
	if f.Projects[project] == nil {
		f.Projects[project] = map[string]map[string]string{}
	}
	if f.Projects[project][stage] == nil {
		f.Projects[project][stage] = map[string]string{}
	}
	f.Projects[project][stage][key] = ref
}

// Delete removes a binding and reports whether there was one.
func (f *File) Delete(project, stage, key string) bool {
	st := f.Projects[project][stage]
	if _, ok := st[key]; !ok {
		return false
	}
	delete(st, key)
	if len(st) == 0 {
		delete(f.Projects[project], stage)
	}
	if len(f.Projects[project]) == 0 {
		delete(f.Projects, project)
	}
	return true
}

// Keys returns the bound keys of project and stage in sorted order.
func (f *File) Keys(project, stage string) []string {
	st := f.Projects[project][stage]
	keys := make([]string, 0, len(st))
	for k := range st {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Save writes the bindings back to their file (mode 0600).
func (f *File) Save() error {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(f); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(f.path, buf.Bytes(), f.perm)
}

// ProjectFileName is the bindings file kept in the repository next to
// tacet.yml. References are not secret, so it is committed: a server or CI
// job that checks out the repository has the same bindings as everyone else.
const ProjectFileName = "tacet.bindings.yml"

// LoadProject reads the project's bindings file, which is written with
// mode 0644 since it is committed and holds no secrets.
func LoadProject(path string) (*File, error) {
	f, err := Load(path)
	if f != nil {
		f.perm = 0o644
	}
	return f, err
}

// Layered combines the project's bindings with the user's own. A user
// binding wins, so one person can point a stage elsewhere without touching
// the repository. Changes go to the project file unless ToUser is set.
type Layered struct {
	User    *File
	Project *File
	ToUser  bool
}

func (l *Layered) target() *File {
	if l.ToUser {
		return l.User
	}
	return l.Project
}

// Get returns the effective reference of key.
func (l *Layered) Get(project, stage, key string) (string, bool) {
	if ref, ok := l.User.Get(project, stage, key); ok {
		return ref, true
	}
	return l.Project.Get(project, stage, key)
}

// Source says which file the effective binding of key comes from:
// "user", "project" or "".
func (l *Layered) Source(project, stage, key string) string {
	if _, ok := l.User.Get(project, stage, key); ok {
		return "user"
	}
	if _, ok := l.Project.Get(project, stage, key); ok {
		return "project"
	}
	return ""
}

// Set binds key in the target file.
func (l *Layered) Set(project, stage, key, ref string) { l.target().Set(project, stage, key, ref) }

// Delete removes key from the target file.
func (l *Layered) Delete(project, stage, key string) bool {
	return l.target().Delete(project, stage, key)
}

// Keys returns the keys bound in either file, sorted.
func (l *Layered) Keys(project, stage string) []string {
	seen := map[string]bool{}
	var keys []string
	for _, f := range []*File{l.Project, l.User} {
		for _, k := range f.Keys(project, stage) {
			if !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
	}
	sort.Strings(keys)
	return keys
}

// Save writes the target file.
func (l *Layered) Save() error { return l.target().Save() }

// Path is the file changes are written to.
func (l *Layered) Path() string { return l.target().Path() }
