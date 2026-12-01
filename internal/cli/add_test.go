package cli

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/nema-im/tacet/internal/backend"
)

// fakeOP stands in for 1Password: vault/item/field paths in a map, plus
// the options each item was created with.
type fakeOP struct {
	values map[string]string
	opts   map[string]backend.ItemOptions // by vault/item
}

func (f *fakeOP) Get(_ context.Context, r backend.Ref) ([]byte, error) {
	v, ok := f.values[r.Path]
	if !ok {
		return nil, backend.ErrNotFound
	}
	return []byte(v), nil
}
func (f *fakeOP) Exists(_ context.Context, r backend.Ref) (bool, error) {
	_, ok := f.values[r.Path]
	return ok, nil
}
func (f *fakeOP) Set(ctx context.Context, r backend.Ref, v []byte) error {
	return f.SetItem(ctx, r, v, backend.ItemOptions{})
}
func (f *fakeOP) SetItem(_ context.Context, r backend.Ref, v []byte, o backend.ItemOptions) error {
	parts := strings.Split(r.Path, "/")
	item := parts[0] + "/" + parts[1]
	if _, ok := f.opts[item]; !ok {
		f.opts[item] = o
	}
	f.values[r.Path] = string(v)
	return nil
}
func (f *fakeOP) List(_ context.Context, prefix string) ([]string, error) {
	seen := map[string]bool{}
	for p := range f.values {
		parts := strings.Split(p, "/")
		if parts[0] == prefix {
			seen[parts[1]+"/"] = true
		}
	}
	var out []string
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}

const testConventions = `version: 1
companies: {nema: Nema}
purposes:
  - {name: ci, vault: "{company} CI", stages: [ci]}
  - {name: runtime, vault: "{company} Server", stage_in_title: true}
tags: [tacet]
strip_prefixes: [DOCKER_]
words: {id: ID}
services:
  slack: {name: Slack, url: https://slack.com}
plain_fields: [client_id]
`

func withFakeOP(t *testing.T) *fakeOP {
	f := &fakeOP{values: map[string]string{
		"Nema Server/nema.modules.slack - Slack OAuth App/Client Secret": "cs",
	}, opts: map[string]backend.ItemOptions{}}
	orig := newRegistry
	newRegistry = func() *backend.Registry {
		reg := orig()
		reg.Register("op", func() (backend.Backend, error) { return f, nil })
		return reg
	}
	t.Cleanup(func() { newRegistry = orig })
	return f
}

func TestAdd(t *testing.T) {
	e := setup(t)
	f := withFakeOP(t)
	conv := filepath.Join(e.dir, "conv.yml")
	os.WriteFile(conv, []byte(testConventions), 0o644)
	t.Setenv("TACET_CONVENTIONS", conv)
	os.WriteFile(filepath.Join(e.dir, "tacet.yml"), []byte("# the module\nversion: 1\nproject: nema/modules/slack\nsecrets:\n  OTHER: {}\n"), 0o644)

	out := e.ok("", "add", "DOCKER_SLACK_BOT_TOKEN", "--stage", "prod", "--dry-run")
	for _, s := range []string{"Nema Server", "nema.modules.slack - Slack Bot Token (prod)", "bot_token", "https://slack.com", "new item"} {
		if !strings.Contains(out, s) {
			t.Errorf("dry run misses %q:\n%s", s, out)
		}
	}
	if len(f.values) != 1 {
		t.Fatal("dry run wrote something")
	}
	if _, _, code := e.tacet("x", "add", "DOCKER_SLACK_BOT_TOKEN", "--stage", "prod"); code == 0 {
		t.Fatal("without a terminal, add must require --yes")
	}

	out = e.ok("xoxb-secret\n", "add", "DOCKER_SLACK_BOT_TOKEN", "--stage", "prod", "--yes")
	if strings.Contains(out, "xoxb") {
		t.Fatalf("value printed:\n%s", out)
	}
	path := "Nema Server/nema.modules.slack - Slack Bot Token (prod)/bot_token"
	if f.values[path] != "xoxb-secret" {
		t.Fatalf("stored: %v", f.values)
	}
	o := f.opts["Nema Server/nema.modules.slack - Slack Bot Token (prod)"]
	if o.URL != "https://slack.com" || len(o.Tags) != 1 || !strings.Contains(o.Notes, "DOCKER_SLACK_BOT_TOKEN") {
		t.Fatalf("options: %+v", o)
	}
	m, _ := os.ReadFile(filepath.Join(e.dir, "tacet.yml"))
	if !strings.Contains(string(m), "# the module") || !strings.Contains(string(m), "DOCKER_SLACK_BOT_TOKEN:") {
		t.Fatalf("manifest:\n%s", m)
	}
	b, _ := os.ReadFile(filepath.Join(e.dir, "tacet.bindings.yml"))
	if !strings.Contains(string(b), "DOCKER_SLACK_BOT_TOKEN: op://"+path) {
		t.Fatalf("bindings:\n%s", b)
	}

	// a second add of the same key is refused
	if _, errOut, code := e.tacet("y", "add", "DOCKER_SLACK_BOT_TOKEN", "--stage", "prod", "--yes"); code == 0 || !strings.Contains(errOut, "already linked") {
		t.Fatalf("re-add: %d %s", code, errOut)
	}

	// adding a field to an existing item
	out = e.ok("sig\n", "add", "SLACK_SIGNING_SECRET", "--stage", "prod", "--yes", "--item", "nema.modules.slack - Slack OAuth App", "--field", "signing_secret")
	if !strings.Contains(out, "new field in existing item") || f.values["Nema Server/nema.modules.slack - Slack OAuth App/signing_secret"] != "sig" {
		t.Fatalf("existing item:\n%s\n%v", out, f.values)
	}
	// an existing field is never overwritten by add
	if _, errOut, code := e.tacet("z", "add", "SLACK_CS", "--stage", "prod", "--yes", "--item", "nema.modules.slack - Slack OAuth App", "--field", "Client Secret"); code == 0 || !strings.Contains(errOut, "already has a value") {
		t.Fatalf("overwrite: %d %s", code, errOut)
	}
	// ci stage goes to the CI vault, without the stage in the title
	out = e.ok("", "add", "GITLAB_TOKEN", "--stage", "ci", "--dry-run")
	if !strings.Contains(out, "Nema CI") || !strings.Contains(out, "nema.modules.slack - Gitlab Token  (new item)") {
		t.Fatalf("ci:\n%s", out)
	}
}

func TestAddWithoutConventions(t *testing.T) {
	e := setup(t)
	withFakeOP(t)
	t.Setenv("TACET_CONVENTIONS", "")
	os.WriteFile(filepath.Join(e.dir, "tacet.yml"), []byte("version: 1\nproject: p\nsecrets: {}\n"), 0o644)
	if _, errOut, code := e.tacet("", "add", "X", "--dry-run"); code == 0 || !strings.Contains(errOut, "no conventions file") {
		t.Fatalf("%d %s", code, errOut)
	}
	out := e.ok("", "add", "X", "--vault", "V", "--item", "my item", "--dry-run")
	if !strings.Contains(out, "op://V/my item/x") {
		t.Fatal(out)
	}
}
