// Package local is the backend for local:// references: one age-encrypted
// file per secret in a store directory.
//
// Every file is encrypted to all recipients listed in <store>/.recipients,
// so a laptop, a CI job and a server can each hold their own identity and
// read the same store. The store contains no plaintext and can be kept in git.
package local

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"filippo.io/age"

	"github.com/nema-im/tacet/internal/backend"
	"github.com/nema-im/tacet/internal/fsutil"
)

// Scheme is the reference scheme of this backend.
const Scheme = "local"

// RecipientsFile is the file in the store that lists who can decrypt it.
const RecipientsFile = ".recipients"

// maxValue bounds a single secret, so a wrong file cannot exhaust memory.
const maxValue = 1 << 20

// Store is a directory of encrypted secrets.
type Store struct {
	Dir          string
	IdentityPath string
}

// New returns a store in dir that decrypts with the identity at identityPath.
func New(dir, identityPath string) *Store { return &Store{Dir: dir, IdentityPath: identityPath} }

var segmentRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)

func (s *Store) file(ref backend.Ref) (string, error) {
	if ref.Scheme != Scheme {
		return "", fmt.Errorf("not a %s reference: %s", Scheme, ref)
	}
	parts := strings.Split(ref.Path, "/")
	for _, p := range parts {
		if !segmentRe.MatchString(p) || p == ".." {
			return "", fmt.Errorf("invalid path in %s: segments must be non-empty, use letters, digits, '.', '_', '-' and must not start with '.' or '-'", ref)
		}
	}
	return filepath.Join(append([]string{s.Dir}, parts...)...) + ".age", nil
}

// Exists reports whether the secret file exists.
func (s *Store) Exists(_ context.Context, ref backend.Ref) (bool, error) {
	p, err := s.file(ref)
	if err != nil {
		return false, err
	}
	_, err = os.Stat(p)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Get decrypts the secret.
func (s *Store) Get(_ context.Context, ref backend.Ref) ([]byte, error) {
	p, err := s.file(ref)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", ref, backend.ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	ids, err := s.identities()
	if err != nil {
		return nil, err
	}
	r, err := age.Decrypt(f, ids...)
	if err != nil {
		return nil, fmt.Errorf("%s: cannot decrypt (is your identity listed in %s?): %w", ref, RecipientsFile, err)
	}
	v, err := io.ReadAll(io.LimitReader(r, maxValue+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ref, err)
	}
	if len(v) > maxValue {
		return nil, fmt.Errorf("%s: value larger than %d bytes", ref, maxValue)
	}
	return v, nil
}

// Set encrypts value to every recipient of the store and writes it.
func (s *Store) Set(_ context.Context, ref backend.Ref, value []byte) error {
	p, err := s.file(ref)
	if err != nil {
		return err
	}
	if len(value) > maxValue {
		return fmt.Errorf("%s: value larger than %d bytes", ref, maxValue)
	}
	recips, err := s.recipients()
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	w, err := age.Encrypt(&buf, recips...)
	if err != nil {
		return err
	}
	if _, err := w.Write(value); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(p, buf.Bytes(), 0o600)
}

// List shows the secrets and folders below prefix ("" is the store root).
func (s *Store) List(_ context.Context, prefix string) ([]string, error) {
	dir := s.Dir
	if prefix = strings.Trim(prefix, "/"); prefix != "" {
		for _, p := range strings.Split(prefix, "/") {
			if !segmentRe.MatchString(p) {
				return nil, fmt.Errorf("invalid path %q", prefix)
			}
		}
		dir = filepath.Join(dir, filepath.FromSlash(prefix))
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		switch {
		case strings.HasPrefix(name, "."):
		case e.IsDir():
			out = append(out, name+"/")
		case strings.HasSuffix(name, ".age"):
			out = append(out, strings.TrimSuffix(name, ".age"))
		}
	}
	return out, nil
}

func (s *Store) identities() ([]age.Identity, error) {
	f, err := os.Open(s.IdentityPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("no identity at %s (create one with `tacet identity`)", s.IdentityPath)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	ids, err := age.ParseIdentities(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.IdentityPath, err)
	}
	return ids, nil
}

// recipients reads <store>/.recipients. A new store is started with the
// caller's own identity as its only recipient.
func (s *Store) recipients() ([]age.Recipient, error) {
	p := filepath.Join(s.Dir, RecipientsFile)
	data, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		own, err := s.ownRecipient()
		if err != nil {
			return nil, err
		}
		content := fmt.Sprintf("# Who can decrypt this store: one age recipient per line.\n# After adding a recipient, existing secrets must be written again to include it.\n%s\n", own)
		if err := fsutil.WriteFileAtomic(p, []byte(content), 0o644); err != nil {
			return nil, err
		}
		data = []byte(content)
	} else if err != nil {
		return nil, err
	}
	recips, err := age.ParseRecipients(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	return recips, nil
}

func (s *Store) ownRecipient() (string, error) {
	ids, err := s.identities()
	if err != nil {
		return "", err
	}
	if r := recipientOf(ids); r != "" {
		return r, nil
	}
	return "", fmt.Errorf("%s holds no age identity to start the store with; create %s by hand", s.IdentityPath, filepath.Join(s.Dir, RecipientsFile))
}

// recipientOf returns the public key of the first identity, preferring a
// post-quantum one.
func recipientOf(ids []age.Identity) string {
	classic := ""
	for _, id := range ids {
		switch x := id.(type) {
		case *age.HybridIdentity:
			return x.Recipient().String()
		case *age.X25519Identity:
			if classic == "" {
				classic = x.Recipient().String()
			}
		}
	}
	return classic
}

// LoadOrCreateIdentity returns the public recipient of the identity at path,
// creating a new identity (mode 0600) if there is none. New identities are
// post-quantum (ML-KEM-768 + X25519, age1pq1...) unless classic is set: a
// classic X25519 identity is only needed to join a store whose recipients are
// all classic, since age refuses to mix the two kinds in one file.
func LoadOrCreateIdentity(path string, classic bool) (recipient string, created bool, err error) {
	if data, err := os.ReadFile(path); err == nil {
		ids, err := age.ParseIdentities(bytes.NewReader(data))
		if err != nil {
			return "", false, fmt.Errorf("%s: %w", path, err)
		}
		if r := recipientOf(ids); r != "" {
			return r, false, nil
		}
		return "", false, fmt.Errorf("%s holds no age identity", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", false, err
	}
	var id interface {
		age.Identity
		String() string
	}
	var rcp string
	if classic {
		x, err := age.GenerateX25519Identity()
		if err != nil {
			return "", false, err
		}
		id, rcp = x, x.Recipient().String()
	} else {
		h, err := age.GenerateHybridIdentity()
		if err != nil {
			return "", false, err
		}
		id, rcp = h, h.Recipient().String()
	}
	content := fmt.Sprintf("# created: %s\n# public key: %s\n%s\n", time.Now().UTC().Format(time.RFC3339), rcp, id)
	if err := fsutil.WriteFileAtomic(path, []byte(content), 0o600); err != nil {
		return "", false, err
	}
	return rcp, true, nil
}
