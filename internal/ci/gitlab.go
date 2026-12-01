// Package ci writes secrets into a CI system's variables, so a pipeline gets
// them without reading a backend itself (or gets the one token it needs to
// read the backend). Values come from tacet references; the CI system only
// ever holds a copy, and the copy is written again on rotation.
package ci

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Variable is a CI variable as tacet shows it: never with its value.
type Variable struct {
	Key         string `json:"key"`
	Protected   bool   `json:"protected"`
	Masked      bool   `json:"masked"`
	Hidden      bool   `json:"hidden"`
	Raw         bool   `json:"raw"`
	Environment string `json:"environment_scope"`
}

// Options of a variable that is written.
type Options struct {
	Protected   bool
	Masked      bool
	Raw         bool
	Environment string // "" means every environment (*)
}

// Target is a group or a project.
type Target struct {
	Group   string // full path, e.g. nema
	Project string // full path, e.g. nema/modules/slack
}

func (t Target) String() string {
	if t.Group != "" {
		return "group " + t.Group
	}
	return "project " + t.Project
}

func (t Target) path() (string, error) {
	switch {
	case t.Group != "" && t.Project == "":
		return "groups/" + url.PathEscape(t.Group), nil
	case t.Project != "" && t.Group == "":
		return "projects/" + url.PathEscape(t.Project), nil
	}
	return "", errors.New("give exactly one of --group or --project")
}

// TopGroup is the first segment of the target's path (nema for
// nema/modules/slack), used to pick a per-group token.
func (t Target) TopGroup() string {
	p := t.Group
	if p == "" {
		p = t.Project
	}
	return strings.SplitN(p, "/", 2)[0]
}

// GitLab talks to the GitLab REST API (v4).
type GitLab struct {
	BaseURL string // e.g. https://gitlab.com
	Token   string
	HTTP    *http.Client
}

// APIError is an error answer from GitLab.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("GitLab: HTTP %d: %s", e.Status, e.Message) }

func (g *GitLab) do(ctx context.Context, method, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(g.BaseURL, "/")+"/api/v4/"+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("PRIVATE-TOKEN", g.Token)
	req.Header.Set("User-Agent", "tacet")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := g.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return &APIError{Status: resp.StatusCode, Message: apiMessage(data)}
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

// apiMessage extracts GitLab's message without echoing anything that could
// be a value: GitLab's validation messages name fields, not their content.
func apiMessage(data []byte) string {
	var m struct {
		Message any    `json:"message"`
		Error   string `json:"error"`
	}
	if json.Unmarshal(data, &m) == nil {
		if m.Error != "" {
			return m.Error
		}
		if m.Message != nil {
			b, _ := json.Marshal(m.Message)
			return string(b)
		}
	}
	return strings.TrimSpace(string(data))
}

// List returns the target's variables (keys and flags only).
func (g *GitLab) List(ctx context.Context, t Target) ([]Variable, error) {
	p, err := t.path()
	if err != nil {
		return nil, err
	}
	var all []Variable
	for page := 1; ; page++ {
		var vs []Variable
		if err := g.do(ctx, http.MethodGet, fmt.Sprintf("%s/variables?per_page=100&page=%d", p, page), nil, &vs); err != nil {
			return nil, err
		}
		all = append(all, vs...)
		if len(vs) < 100 {
			break
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Key < all[j].Key })
	return all, nil
}

func scope(o Options) string {
	if o.Environment == "" {
		return "*"
	}
	return o.Environment
}

// Set creates the variable or updates its value and flags. It reports
// whether the variable was created.
func (g *GitLab) Set(ctx context.Context, t Target, key, value string, o Options) (bool, error) {
	p, err := t.path()
	if err != nil {
		return false, err
	}
	vs, err := g.List(ctx, t)
	if err != nil {
		return false, err
	}
	env := scope(o)
	exists := false
	for _, v := range vs {
		if v.Key == key && v.Environment == env {
			exists = true
		}
	}
	body := map[string]any{
		"key": key, "value": value, "protected": o.Protected, "masked": o.Masked,
		"raw": o.Raw, "environment_scope": env,
	}
	if exists {
		path := fmt.Sprintf("%s/variables/%s?filter[environment_scope]=%s", p, url.PathEscape(key), url.QueryEscape(env))
		return false, g.do(ctx, http.MethodPut, path, body, nil)
	}
	if o.Masked {
		// Masked and hidden: the value can never be shown in the UI again.
		body["masked_and_hidden"] = true
	}
	return true, g.do(ctx, http.MethodPost, p+"/variables", body, nil)
}

// Delete removes the variable.
func (g *GitLab) Delete(ctx context.Context, t Target, key, env string) error {
	p, err := t.path()
	if err != nil {
		return err
	}
	if env == "" {
		env = "*"
	}
	return g.do(ctx, http.MethodDelete, fmt.Sprintf("%s/variables/%s?filter[environment_scope]=%s", p, url.PathEscape(key), url.QueryEscape(env)), nil, nil)
}

// Maskable reports why GitLab would refuse to mask value, or "" if it can.
// GitLab needs at least 8 characters on one line, without spaces.
func Maskable(value string) string {
	switch {
	case len(value) < 8:
		return "shorter than 8 characters"
	case strings.ContainsAny(value, "\n\r"):
		return "has more than one line"
	case strings.ContainsAny(value, " \t"):
		return "contains spaces"
	}
	return ""
}
