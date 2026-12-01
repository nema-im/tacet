package conventions

import (
	"strings"
	"testing"
)

const sample = `
version: 1
companies: {nema: Nema}
purposes:
  - name: ci
    vault: "{company} CI"
    stages: [ci]
  - name: runtime
    vault: "{company} Server"
    stage_in_title: true
title: "{project} - {service} {kind}{stage}"
tags: [tacet]
strip_prefixes: [DOCKER_]
words: {api: API, id: ID, oauth: OAuth}
services:
  slack: {name: Slack, url: https://slack.com}
  app_store_connect: {name: App Store Connect, url: https://appstoreconnect.apple.com}
  openai: {name: OpenAI, url: https://openai.com}
plain_fields: [client_id]
`

func load(t *testing.T) *Conventions {
	t.Helper()
	c, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPropose(t *testing.T) {
	c := load(t)
	cases := []struct {
		in                                Input
		vault, title, field, url, purpose string
		plain                             bool
	}{
		{Input{Key: "DOCKER_SLACK_BOT_TOKEN", Project: "nema/modules/slack", Stage: "prod"},
			"Nema Server", "nema.modules.slack - Slack Bot Token (prod)", "bot_token", "https://slack.com", "runtime", false},
		{Input{Key: "SLACK_CLIENT_ID", Project: "nema/modules/slack", Stage: "prod"},
			"Nema Server", "nema.modules.slack - Slack Client ID (prod)", "client_id", "https://slack.com", "runtime", true},
		{Input{Key: "GITLAB_TOKEN", Project: "nema/modules/slack", Stage: "ci"},
			"Nema CI", "nema.modules.slack - Gitlab Token", "token", "", "ci", false},
		{Input{Key: "APP_STORE_CONNECT_API_KEY", Project: "highcovery/app", Stage: "prod"},
			"Highcovery Server", "highcovery.app - App Store Connect API Key (prod)", "api_key", "https://appstoreconnect.apple.com", "runtime", false},
		{Input{Key: "OPENAI", Project: "nema/services/backend", Stage: "dev", Service: "OpenAI"},
			"Nema Server", "nema.services.backend - OpenAI Secret (dev)", "credential", "https://openai.com", "runtime", false},
	}
	for _, tc := range cases {
		p, err := c.Propose(tc.in)
		if err != nil {
			t.Fatalf("%s: %v", tc.in.Key, err)
		}
		got := []string{p.Vault, p.Title, p.Field, p.URL, p.Purpose}
		want := []string{tc.vault, tc.title, tc.field, tc.url, tc.purpose}
		if strings.Join(got, "|") != strings.Join(want, "|") || p.Plain != tc.plain {
			t.Errorf("%s:\n got  %q plain=%v\n want %q plain=%v", tc.in.Key, got, p.Plain, want, tc.plain)
		}
	}
}

func TestProposeOverrides(t *testing.T) {
	c := load(t)
	p, err := c.Propose(Input{Key: "X_TOKEN", Project: "nema/a", Stage: "prod", Purpose: "ci", Service: "Sentry", Kind: "Auth Token", Field: "auth_token"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Vault != "Nema CI" || p.Title != "nema.a - Sentry Auth Token" || p.Field != "auth_token" {
		t.Fatalf("%+v", p)
	}
	if _, err := c.Propose(Input{Key: "X", Project: "p", Purpose: "nope"}); err == nil {
		t.Fatal("unknown purpose must fail")
	}
}

func TestParseRejects(t *testing.T) {
	for name, src := range map[string]string{
		"version":  "version: 2\npurposes: [{name: a, vault: b}]\n",
		"purposes": "version: 1\n",
		"vault":    "version: 1\npurposes: [{name: a}]\n",
		"twice":    "version: 1\npurposes: [{name: a, vault: b}, {name: a, vault: c}]\n",
		"unknown":  "version: 1\npurposes: [{name: a, vault: b}]\nvaults: {}\n",
	} {
		if _, err := Parse([]byte(src)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}
