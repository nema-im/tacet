package manifest

import (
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
	}
	for name, src := range cases {
		if _, err := Parse([]byte(src)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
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
