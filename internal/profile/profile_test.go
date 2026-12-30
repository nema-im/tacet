package profile

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sample = `
version: 1
profiles:
  acme:
    name: Acme Example Ltd
    street: 1 Example Street
    postcode: "01234"
    city: {de: Müsterstadt, en: Exampletown}
    note: "Tom & Jerry <x>"
    former:
      - {until: "2026-01-31", find: ["9 Old Road"]}
pages: ["https://example.com/imprint"]
`

const rendered = `{
  "city": {
    "de": "Müsterstadt",
    "en": "Exampletown"
  },
  "name": "Acme Example Ltd",
  "note": "Tom & Jerry <x>",
  "postcode": "01234",
  "street": "1 Example Street"
}
`

func TestRender(t *testing.T) {
	f, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	p, err := f.Get("acme")
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.Render()
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != rendered {
		t.Fatalf("got\n%s", got)
	}
	if _, err := f.Get("other"); err == nil || !strings.Contains(err.Error(), "acme") {
		t.Fatalf("unknown profile: %v", err)
	}
}

func TestParseJSON(t *testing.T) {
	f, err := Parse([]byte(`{"version": 1, "profiles": {"acme": {"postcode": "01234", "since": "2026-01-31"}}, "used_by": {"x": "acme"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if f.Profiles["acme"]["postcode"] != "01234" || f.Profiles["acme"]["since"] != "2026-01-31" {
		t.Fatalf("%#v", f.Profiles["acme"])
	}
}

func TestParseRejects(t *testing.T) {
	cases := map[string]string{
		"empty":    "",
		"version":  "version: 2\nprofiles: {a: {name: x}}\n",
		"none":     "version: 1\n",
		"no field": "version: 1\nprofiles: {a: {}}\n",
		"number":   "version: 1\nprofiles: {a: {postcode: 01234}}\n",
		"date":     "version: 1\nprofiles: {a: {since: 2026-01-31}}\n",
		"nested":   "version: 1\nprofiles: {a: {city: {de: 5}}}\n",
		"null":     "version: 1\nprofiles: {a: {name: }}\n",
	}
	for name, src := range cases {
		if _, err := Parse([]byte(src)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestSyncAndCheck(t *testing.T) {
	p := Profile{"name": "Acme Example Ltd", Former: []any{"x"}}
	path := filepath.Join(t.TempDir(), "app", "profile.json")
	want := func(s State) {
		t.Helper()
		if got, err := p.Check(path); err != nil || got != s {
			t.Fatalf("state %v, %v; want %v", got, err, s)
		}
	}
	want(Missing)
	if wrote, err := p.Sync(path); err != nil || !wrote {
		t.Fatalf("first sync: %v %v", wrote, err)
	}
	want(Current)
	if wrote, err := p.Sync(path); err != nil || wrote {
		t.Fatalf("second sync wrote again: %v %v", wrote, err)
	}
	data, _ := os.ReadFile(path)
	os.WriteFile(path, []byte(strings.ReplaceAll(string(data), "\n", "\r\n")), 0o644)
	want(Current)
	p["name"] = "Acme Renamed Ltd"
	want(Outdated)
}

func TestFind(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TACET_PROFILES", "")
	if got := Find(home); got != "" {
		t.Fatalf("found %q", got)
	}
	js, yml := filepath.Join(home, "profiles.json"), filepath.Join(home, "profiles.yml")
	os.WriteFile(js, nil, 0o600)
	if got := Find(home); got != js {
		t.Fatalf("got %q", got)
	}
	os.WriteFile(yml, nil, 0o600)
	if got := Find(home); got != yml {
		t.Fatalf("got %q", got)
	}
	t.Setenv("TACET_PROFILES", "/elsewhere.json")
	if got := Find(home); got != "/elsewhere.json" {
		t.Fatalf("got %q", got)
	}
}

func TestFindFiles(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"a", "b/nested", "a/node_modules/x", ".hidden/y"} {
		dir := filepath.Join(root, filepath.FromSlash(d))
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, "tacet.yml"), nil, 0o644)
	}
	got, err := FindFiles(root, "tacet.yml", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !strings.Contains(got[0], "a") || !strings.Contains(got[1], "nested") {
		t.Fatalf("%v", got)
	}
	if _, err := FindFiles(filepath.Join(root, "nope"), "tacet.yml", io.Discard); err == nil {
		t.Fatal("missing root accepted")
	}
}
