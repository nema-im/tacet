package local

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nema-im/tacet/internal/backend"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	id := filepath.Join(dir, "identity.txt")
	if _, created, err := LoadOrCreateIdentity(id, false); err != nil || !created {
		t.Fatalf("identity: created=%v err=%v", created, err)
	}
	return New(filepath.Join(dir, "store"), id)
}

func ref(t *testing.T, s string) backend.Ref {
	t.Helper()
	r, err := backend.ParseRef(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRoundTrip(t *testing.T) {
	s, ctx := newStore(t), context.Background()
	r := ref(t, "local://nema/slack/prod/CLIENT_SECRET")

	if ok, err := s.Exists(ctx, r); err != nil || ok {
		t.Fatalf("exists before set: %v %v", ok, err)
	}
	if _, err := s.Get(ctx, r); !errors.Is(err, backend.ErrNotFound) {
		t.Fatalf("get before set: %v", err)
	}
	if err := s.Set(ctx, r, []byte("s3cr'et\nline")); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.Exists(ctx, r); !ok {
		t.Fatal("not stored")
	}
	v, err := s.Get(ctx, r)
	if err != nil || string(v) != "s3cr'et\nline" {
		t.Fatalf("get = %q, %v", v, err)
	}

	file := filepath.Join(s.Dir, "nema", "slack", "prod", "CLIENT_SECRET.age")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "s3cr") {
		t.Fatal("plaintext on disk")
	}
	if fi, _ := os.Stat(file); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", fi.Mode().Perm())
	}
	if _, err := os.Stat(filepath.Join(s.Dir, RecipientsFile)); err != nil {
		t.Fatal("recipients file not created")
	}
}

func TestOtherIdentityCannotRead(t *testing.T) {
	a, b, ctx := newStore(t), newStore(t), context.Background()
	r := ref(t, "local://x")
	if err := a.Set(ctx, r, []byte("v")); err != nil {
		t.Fatal(err)
	}
	b.Dir = a.Dir // same store, identity not among its recipients
	if _, err := b.Get(ctx, r); err == nil {
		t.Fatal("foreign identity decrypted the store")
	}
}

func TestInvalidPaths(t *testing.T) {
	s, ctx := newStore(t), context.Background()
	for _, p := range []string{"local://../x", "local://a//b", "local://.hidden", "local://a/../b", "local://a/b/", "local://-x"} {
		if err := s.Set(ctx, ref(t, p), []byte("v")); err == nil {
			t.Errorf("%s: expected an error", p)
		}
	}
}

func TestIdentityKinds(t *testing.T) {
	dir, ctx := t.TempDir(), context.Background()
	pq, classic := filepath.Join(dir, "pq.txt"), filepath.Join(dir, "classic.txt")
	rPQ, _, err := LoadOrCreateIdentity(pq, false)
	if err != nil || !strings.HasPrefix(rPQ, "age1pq1") {
		t.Fatalf("post-quantum by default: %q %v", rPQ, err)
	}
	rC, _, err := LoadOrCreateIdentity(classic, true)
	if err != nil || strings.HasPrefix(rC, "age1pq1") || !strings.HasPrefix(rC, "age1") {
		t.Fatalf("classic: %q %v", rC, err)
	}
	// Loading again returns the same key and does not create a new one.
	if again, created, err := LoadOrCreateIdentity(pq, true); err != nil || created || again != rPQ {
		t.Fatalf("reload: %q %v %v", again, created, err)
	}

	// A classic store keeps working.
	s := New(filepath.Join(dir, "classic-store"), classic)
	r := ref(t, "local://a/b")
	if err := s.Set(ctx, r, []byte("v")); err != nil {
		t.Fatal(err)
	}
	if v, err := s.Get(ctx, r); err != nil || string(v) != "v" {
		t.Fatalf("classic get: %q %v", v, err)
	}

	// age refuses to mix kinds, so a mixed store fails loudly instead of
	// writing a file a quantum computer could open.
	os.WriteFile(filepath.Join(dir, "classic-store", RecipientsFile), []byte(rC+"\n"+rPQ+"\n"), 0o644)
	if err := s.Set(ctx, r, []byte("w")); err == nil || !strings.Contains(err.Error(), "post-quantum") {
		t.Fatalf("mixed recipients: %v", err)
	}
}
