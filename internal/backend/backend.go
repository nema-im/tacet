// Package backend defines where secret values live. A reference has the form
// scheme://path; the scheme selects the backend, the path means whatever that
// backend makes of it. The core of tacet knows no backend by name.
package backend

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// ErrNotFound is returned (wrapped) when a reference points at nothing.
var ErrNotFound = errors.New("not found")

// Ref is a parsed reference such as local://nema/slack/client_secret.
type Ref struct {
	Scheme string
	Path   string
}

func (r Ref) String() string { return r.Scheme + "://" + r.Path }

var schemeRe = regexp.MustCompile(`^[a-z][a-z0-9+.-]*$`)

// ParseRef parses scheme://path.
func ParseRef(s string) (Ref, error) {
	i := strings.Index(s, "://")
	if i <= 0 {
		return Ref{}, fmt.Errorf("invalid reference %q: expected scheme://path", s)
	}
	r := Ref{Scheme: s[:i], Path: s[i+3:]}
	if !schemeRe.MatchString(r.Scheme) {
		return Ref{}, fmt.Errorf("invalid reference %q: bad scheme %q", s, r.Scheme)
	}
	if r.Path == "" {
		return Ref{}, fmt.Errorf("invalid reference %q: empty path", s)
	}
	return r, nil
}

// Backend stores and returns secret values.
type Backend interface {
	// Get returns the value behind ref, or an error wrapping ErrNotFound.
	Get(ctx context.Context, ref Ref) ([]byte, error)
	// Set stores value under ref, replacing what was there.
	Set(ctx context.Context, ref Ref, value []byte) error
	// Exists reports whether ref points at a value, without reading it.
	Exists(ctx context.Context, ref Ref) (bool, error)
}

// ItemOptions describe a new entry for backends that keep items with
// metadata (1Password): category, tags, website (1Password shows the
// service's logo for it) and notes. Plain stores the field visibly (an ID,
// a username) instead of concealed. Backends without items ignore them.
type ItemOptions struct {
	Category string
	Tags     []string
	URL      string
	Notes    string
	Plain    bool
}

// ItemSetter is implemented by backends that use ItemOptions when Set
// creates an item or a field.
type ItemSetter interface {
	SetItem(ctx context.Context, ref Ref, value []byte, opts ItemOptions) error
}

// Lister is implemented by backends that can show what lies below a
// reference prefix (names only, never values).
type Lister interface {
	List(ctx context.Context, prefix string) ([]string, error)
}

// Factory creates a backend on first use, so a backend that is not
// configured only fails when a reference actually needs it.
type Factory func() (Backend, error)

// Registry resolves schemes to backends.
type Registry struct {
	factories map[string]Factory
	open      map[string]Backend
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{factories: map[string]Factory{}, open: map[string]Backend{}}
}

// Register makes scheme available.
func (r *Registry) Register(scheme string, f Factory) { r.factories[scheme] = f }

// Known reports whether scheme is registered.
func (r *Registry) Known(scheme string) bool { _, ok := r.factories[scheme]; return ok }

// Schemes lists the registered schemes.
func (r *Registry) Schemes() []string {
	s := make([]string, 0, len(r.factories))
	for k := range r.factories {
		s = append(s, k)
	}
	sort.Strings(s)
	return s
}

// For returns the backend for ref's scheme.
func (r *Registry) For(ref Ref) (Backend, error) { return r.ForScheme(ref.Scheme) }

// ForScheme returns the backend registered for scheme.
func (r *Registry) ForScheme(scheme string) (Backend, error) {
	if b, ok := r.open[scheme]; ok {
		return b, nil
	}
	f, ok := r.factories[scheme]
	if !ok {
		return nil, fmt.Errorf("unknown backend %q (available: %s)", scheme, strings.Join(r.Schemes(), ", "))
	}
	b, err := f()
	if err != nil {
		return nil, fmt.Errorf("backend %s: %w", scheme, err)
	}
	r.open[scheme] = b
	return b, nil
}
