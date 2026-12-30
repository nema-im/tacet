package manifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	m, err := Parse([]byte(`
version: 1
project: nema/slack
secrets:
  GITLAB_TOKEN:
  SLACK_SIGNING_SECRET: { optional: true, description: webhooks }
`))
	if err != nil {
		t.Fatal(err)
	}
	if m.Project != "nema/slack" {
		t.Fatalf("project = %q", m.Project)
	}
	if got := strings.Join(m.Keys(), ","); got != "GITLAB_TOKEN,SLACK_SIGNING_SECRET" {
		t.Fatalf("keys = %s", got)
	}
	if m.Secrets["GITLAB_TOKEN"] == nil || m.Secrets["GITLAB_TOKEN"].Optional {
		t.Fatal("empty entry must become a required secret")
	}
	if !m.Secrets["SLACK_SIGNING_SECRET"].Optional {
		t.Fatal("optional lost")
	}
}

func TestParseRejects(t *testing.T) {
	cases := map[string]string{
		"version":     "version: 2\nproject: x\n",
		"project":     "version: 1\nsecrets: {A: {}}\n",
		"key":         "version: 1\nproject: x\nsecrets: {1A: {}}\n",
		"unknown":     "version: 1\nproject: x\nvalues: {}\n",
		"empty":       "",
		"secretfield": "version: 1\nproject: x\nsecrets: {A: {value: oops}}\n",

		"profile empty":    "version: 1\nproject: x\nprofile: {}\n",
		"profile no write": "version: 1\nproject: x\nprofile: {use: acme}\n",
		"profile outside":  "version: 1\nproject: x\nprofile: {use: acme, write: ../profile.json}\n",
		"profile absolute": "version: 1\nproject: x\nprofile: {use: acme, write: /tmp/profile.json}\n",
		"profile not json": "version: 1\nproject: x\nprofile: {use: acme, write: tacet.yml}\n",
		"profile field":    "version: 1\nproject: x\nprofile: {use: acme, write: p.json, street: oops}\n",
	}
	for name, src := range cases {
		if _, err := Parse([]byte(src)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestProfile(t *testing.T) {
	m, err := Parse([]byte("version: 1\nproject: x\nprofile:\n  use: acme\n  write: app/profile.json\n"))
	if err != nil {
		t.Fatal(err)
	}
	m.Path = filepath.Join("some", "dir", FileName)
	if m.Profile.Use != "acme" || m.ProfilePath() != filepath.Join("some", "dir", "app", "profile.json") {
		t.Fatalf("%+v %s", m.Profile, m.ProfilePath())
	}
	plain := &Manifest{Version: 1, Project: "p"}
	if data, _ := plain.Marshal(); strings.Contains(string(data), "profile") || plain.ProfilePath() != "" {
		t.Fatalf("a manifest without a profile mentions one:\n%s", data)
	}
}

func TestStages(t *testing.T) {
	m, err := Parse([]byte("version: 1\nproject: p\nsecrets:\n  GITLAB_TOKEN: {stages: [ci, prod]}\n  DB: {}\n  ONLY_PROD: {stages: [prod]}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(m.KeysFor("ci"), ","); got != "DB,GITLAB_TOKEN" {
		t.Fatalf("ci = %s", got)
	}
	if got := strings.Join(m.KeysFor("prod"), ","); got != "DB,GITLAB_TOKEN,ONLY_PROD" {
		t.Fatalf("prod = %s", got)
	}
}

func TestMarshalRoundTrip(t *testing.T) {
	m := &Manifest{Version: 1, Project: "p", Secrets: map[string]*Secret{"B": {}, "A": {Optional: true}}}
	data, err := m.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	back, err := Parse(data)
	if err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	if !back.Secrets["A"].Optional || back.Secrets["B"].Optional {
		t.Fatalf("round trip changed the manifest:\n%s", data)
	}
}

func TestAddToFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "tacet.yml")
	src := "# what the module needs\nversion: 1\nproject: nema/modules/slack\nsecrets:\n  # runtime\n  A:\n    stages: [prod]\n"
	os.WriteFile(p, []byte(src), 0o644)
	if err := AddToFile(p, "SLACK_BOT_TOKEN", Secret{Stages: []string{"prod"}}); err != nil {
		t.Fatal(err)
	}
	if err := AddToFile(p, "A", Secret{Optional: true}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(p)
	got := string(data)
	for _, s := range []string{"# what the module needs", "# runtime", "SLACK_BOT_TOKEN:", "stages: [prod]"} {
		if !strings.Contains(got, s) {
			t.Errorf("missing %q in\n%s", s, got)
		}
	}
	m, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Secrets["SLACK_BOT_TOKEN"].In("prod") || m.Secrets["SLACK_BOT_TOKEN"].In("ci") || m.Secrets["A"].Optional {
		t.Fatalf("%+v\n%s", m.Secrets, got)
	}
	os.WriteFile(p, []byte("version: 1\nproject: p\nsecrets:\n"), 0o644)
	if err := AddToFile(p, "B", Secret{}); err != nil {
		t.Fatal(err)
	}
	if m, err := Load(p); err != nil || m.Secrets["B"] == nil {
		t.Fatalf("%v %+v", err, m)
	}
}
