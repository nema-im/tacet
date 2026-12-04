// Package conventions holds a team's rules for where a new secret goes and
// how it is named, so `tacet add` can propose an entry instead of asking for
// every part of it. The rules are data (conventions.yml), never built in:
// without a file, tacet proposes nothing and asks.
//
//	version: 1
//	companies: {nema: Nema, highcovery: Highcovery}
//	purposes:
//	  - name: ci
//	    label: only while building (CI)
//	    vault: "{company} CI"
//	    stages: [ci]
//	  - name: runtime
//	    label: read by the service at runtime
//	    vault: "{company} Server"
//	    stage_in_title: true
//	title: "{project} - {service} {kind}{stage}"
//	stage_format: " ({stage})"
//	tags: [tacet]
//	strip_prefixes: [DOCKER_]
//	words: {api: API, id: ID, oauth: OAuth}
//	services:
//	  slack: {name: Slack, url: https://slack.com}
//	plain_fields: [client_id, app_id, username]
package conventions

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// FileName is looked up in the tacet directory (~/.config/tacet).
const FileName = "conventions.yml"

// Purpose is one reason a secret exists (read at runtime, needed to build,
// ...). It decides the vault and whether the stage goes into the title.
type Purpose struct {
	Name         string   `yaml:"name"`
	Label        string   `yaml:"label,omitempty"`
	Vault        string   `yaml:"vault"`
	Stages       []string `yaml:"stages,omitempty,flow"`
	StageInTitle bool     `yaml:"stage_in_title,omitempty"`
}

// Service is the spelling and website of a service; the website makes
// 1Password show the service's logo on the item.
type Service struct {
	Name string `yaml:"name"`
	URL  string `yaml:"url,omitempty"`
}

// CI says where `tacet ci` writes variables and which token it uses.
// The token is a reference; {group} is the target's top-level group, so
// each group can have its own token:
//
//	ci:
//	  gitlab:
//	    url: https://gitlab.example.com
//	    token: "op://Infra/tacet - GitLab Token ({group})/token"
type CI struct {
	GitLab GitLabCI `yaml:"gitlab,omitempty"`
	GitHub GitHubCI `yaml:"github,omitempty"`
}

// GitHubCI is the GitHub part of CI. The token is a reference; {owner} is
// the repository owner or organization:
//
//	ci:
//	  github:
//	    token: "op://Infra/tacet - GitHub Token ({owner})/token"
type GitHubCI struct {
	URL   string `yaml:"url,omitempty"` // API URL for GitHub Enterprise; default https://api.github.com
	Token string `yaml:"token,omitempty"`
}

// TokenRef returns the token reference for an owner.
func (g GitHubCI) TokenRef(owner string) string {
	return expand(g.Token, map[string]string{"owner": owner})
}

// GitLabCI is the GitLab part of CI.
type GitLabCI struct {
	URL   string `yaml:"url,omitempty"`
	Token string `yaml:"token,omitempty"`
}

// TokenRef returns the token reference for a top-level group.
func (g GitLabCI) TokenRef(group string) string {
	return expand(g.Token, map[string]string{"group": group})
}

// Conventions is the content of conventions.yml.
type Conventions struct {
	Version       int                `yaml:"version"`
	Companies     map[string]string  `yaml:"companies,omitempty"`
	Purposes      []Purpose          `yaml:"purposes"`
	Title         string             `yaml:"title"`
	StageFormat   string             `yaml:"stage_format,omitempty"`
	Category      string             `yaml:"category,omitempty"`
	Tags          []string           `yaml:"tags,omitempty,flow"`
	StripPrefixes []string           `yaml:"strip_prefixes,omitempty,flow"`
	Words         map[string]string  `yaml:"words,omitempty"`
	Services      map[string]Service `yaml:"services,omitempty"`
	PlainFields   []string           `yaml:"plain_fields,omitempty,flow"`
	Notes         string             `yaml:"notes,omitempty"`
	CI            CI                 `yaml:"ci,omitempty"`

	Path string `yaml:"-"`
}

// Parse decodes and checks a conventions file.
func Parse(data []byte) (*Conventions, error) {
	var c Conventions
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("conventions file is empty")
		}
		return nil, err
	}
	if c.Version != 1 {
		return nil, fmt.Errorf("unsupported conventions version %d (this tacet understands version 1)", c.Version)
	}
	if len(c.Purposes) == 0 {
		return nil, errors.New("conventions: no purposes")
	}
	seen := map[string]bool{}
	for _, p := range c.Purposes {
		if p.Name == "" || p.Vault == "" {
			return nil, errors.New("conventions: every purpose needs a name and a vault")
		}
		if seen[p.Name] {
			return nil, fmt.Errorf("conventions: purpose %q twice", p.Name)
		}
		seen[p.Name] = true
	}
	if c.Title == "" {
		c.Title = "{project} - {service} {kind}{stage}"
	}
	if c.StageFormat == "" {
		c.StageFormat = " ({stage})"
	}
	return &c, nil
}

// Find returns the conventions file to use: explicit path, $TACET_CONVENTIONS,
// else conventions.yml in the tacet directory. "" means there is none.
func Find(explicit, tacetHome string) string {
	for _, p := range []string{explicit, os.Getenv("TACET_CONVENTIONS")} {
		if p != "" {
			return p
		}
	}
	p := filepath.Join(tacetHome, FileName)
	if _, err := os.Stat(p); err == nil {
		return p
	}
	return ""
}

// Load reads the conventions at path.
func Load(path string) (*Conventions, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c.Path = path
	return c, nil
}

// Proposal is what `tacet add` suggests for one secret. Every part can be
// changed before anything is written.
type Proposal struct {
	Purpose string
	Vault   string
	Title   string
	Field   string
	Service string
	Kind    string
	URL     string
	Plain   bool
	Tags    []string
}

// Input is what tacet knows about the secret.
type Input struct {
	Key     string // e.g. DOCKER_SLACK_BOT_TOKEN
	Project string // manifest project, e.g. nema/modules/slack
	Stage   string // e.g. prod
	Purpose string // optional: force a purpose by name
	Service string // optional overrides
	Kind    string
	Field   string
}

// ProjectPrefix turns nema/modules/slack into nema.modules.slack.
func ProjectPrefix(project string) string {
	return strings.ToLower(strings.ReplaceAll(strings.Trim(project, "/"), "/", "."))
}

// PurposeFor returns the purpose named name, else the first one listing
// stage, else the first one without stages.
func (c *Conventions) PurposeFor(name, stage string) (Purpose, error) {
	if name != "" {
		for _, p := range c.Purposes {
			if p.Name == name {
				return p, nil
			}
		}
		return Purpose{}, fmt.Errorf("no purpose %q in %s (have %s)", name, c.Path, strings.Join(c.PurposeNames(), ", "))
	}
	for _, p := range c.Purposes {
		for _, s := range p.Stages {
			if s == stage {
				return p, nil
			}
		}
	}
	for _, p := range c.Purposes {
		if len(p.Stages) == 0 {
			return p, nil
		}
	}
	return Purpose{}, fmt.Errorf("no purpose in %s fits stage %q", c.Path, stage)
}

// PurposeNames lists the purposes in file order.
func (c *Conventions) PurposeNames() []string {
	var n []string
	for _, p := range c.Purposes {
		n = append(n, p.Name)
	}
	return n
}

// Propose derives vault, title and field for in.
func (c *Conventions) Propose(in Input) (Proposal, error) {
	pur, err := c.PurposeFor(in.Purpose, in.Stage)
	if err != nil {
		return Proposal{}, err
	}
	prefix := ProjectPrefix(in.Project)
	company := strings.SplitN(prefix, ".", 2)[0]
	companyName := c.Companies[company]
	if companyName == "" {
		companyName = titleWord(company)
	}

	svcKey, rest := c.splitKey(in.Key)
	svc := c.Services[svcKey]
	if svc.Name == "" {
		svc.Name = c.spell(strings.Split(svcKey, "_"))
	}
	p := Proposal{
		Purpose: pur.Name,
		Service: svc.Name,
		URL:     svc.URL,
		Kind:    c.spell(rest),
		Field:   strings.ToLower(strings.Join(rest, "_")),
		Tags:    append([]string(nil), c.Tags...),
	}
	if in.Service != "" {
		p.Service = in.Service
	}
	if in.Kind != "" {
		p.Kind = in.Kind
	}
	if in.Field != "" {
		p.Field = in.Field
	}
	if p.Field == "" {
		p.Field = "credential"
	}
	if p.Kind == "" {
		p.Kind = "Secret"
	}
	for _, f := range c.PlainFields {
		if f == p.Field {
			p.Plain = true
		}
	}
	p.Vault = expand(pur.Vault, map[string]string{"company": companyName, "project": prefix})
	stage := ""
	if pur.StageInTitle && in.Stage != "" {
		stage = expand(c.StageFormat, map[string]string{"stage": in.Stage})
	}
	p.Title = c.TitleFor(prefix, p.Service, p.Kind, stage, companyName)
	if strings.Contains(p.Title, "/") {
		return Proposal{}, fmt.Errorf("title %q contains / which references cannot address", p.Title)
	}
	return p, nil
}

// TitleFor renders the title template.
func (c *Conventions) TitleFor(prefix, service, kind, stage, company string) string {
	t := expand(c.Title, map[string]string{"project": prefix, "service": service, "kind": kind, "stage": stage, "company": company})
	return strings.Join(strings.Fields(t), " ")
}

// splitKey strips a known prefix and splits the key into the service (the
// longest leading words naming a known service, else the first word) and
// the rest.
func (c *Conventions) splitKey(key string) (string, []string) {
	k := strings.ToUpper(key)
	prefixes := append([]string(nil), c.StripPrefixes...)
	sort.Slice(prefixes, func(i, j int) bool { return len(prefixes[i]) > len(prefixes[j]) })
	for _, p := range prefixes {
		if p != "" && strings.HasPrefix(k, strings.ToUpper(p)) && len(k) > len(p) {
			k = k[len(p):]
			break
		}
	}
	words := strings.Split(strings.ToLower(strings.Trim(k, "_")), "_")
	for n := len(words) - 1; n >= 1; n-- {
		cand := strings.Join(words[:n], "_")
		if _, ok := c.Services[cand]; ok {
			return cand, words[n:]
		}
	}
	return words[0], words[1:]
}

// spell writes words for a title: known spellings (API, ID, OAuth), else
// capitalised.
func (c *Conventions) spell(words []string) string {
	var out []string
	for _, w := range words {
		if w == "" {
			continue
		}
		if s, ok := c.Words[strings.ToLower(w)]; ok {
			out = append(out, s)
		} else {
			out = append(out, titleWord(w))
		}
	}
	return strings.Join(out, " ")
}

func titleWord(w string) string {
	if w == "" {
		return w
	}
	return strings.ToUpper(w[:1]) + strings.ToLower(w[1:])
}

func expand(tmpl string, vars map[string]string) string {
	for k, v := range vars {
		tmpl = strings.ReplaceAll(tmpl, "{"+k+"}", v)
	}
	return tmpl
}
