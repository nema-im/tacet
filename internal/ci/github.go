package ci

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/nacl/box"
)

// GitHub writes GitHub Actions secrets through the REST API. GitHub only
// accepts values sealed to the target's public key (libsodium sealed box),
// so the value leaves this process encrypted; GitHub never shows it again.
//
// Targets: a repository (owner/repo), an environment of a repository, or an
// organization (visible to its private repositories by default).
type GitHub struct {
	BaseURL string // default https://api.github.com
	Token   string
	HTTP    *http.Client
}

// GitHubTarget is where a secret goes.
type GitHubTarget struct {
	Repo        string // owner/repo
	Org         string // organization
	Environment string // environment of Repo (deployment environment)
	Visibility  string // organization secrets: all, private (default) or selected
}

func (t GitHubTarget) String() string {
	switch {
	case t.Org != "":
		return "GitHub organization " + t.Org
	case t.Environment != "":
		return "GitHub " + t.Repo + " (environment " + t.Environment + ")"
	}
	return "GitHub " + t.Repo
}

var repoRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

func (t GitHubTarget) path() (string, error) {
	switch {
	case t.Org != "" && t.Repo == "":
		if t.Environment != "" {
			return "", errors.New("environments belong to a repository: give --repo with --github-env")
		}
		return "orgs/" + url.PathEscape(t.Org) + "/actions/secrets", nil
	case t.Repo != "" && t.Org == "":
		if !repoRe.MatchString(t.Repo) {
			return "", fmt.Errorf("invalid repository %q: expected owner/repo", t.Repo)
		}
		owner, name, _ := strings.Cut(t.Repo, "/")
		base := "repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name)
		if t.Environment != "" {
			return base + "/environments/" + url.PathEscape(t.Environment) + "/secrets", nil
		}
		return base + "/actions/secrets", nil
	}
	return "", errors.New("give exactly one of --repo or --org")
}

var secretNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ValidGitHubName reports why GitHub would refuse name, or "" if it accepts it.
func ValidGitHubName(name string) string {
	switch {
	case !secretNameRe.MatchString(name):
		return "only letters, digits and _, not starting with a digit"
	case strings.HasPrefix(strings.ToUpper(name), "GITHUB_"):
		return "names starting with GITHUB_ are reserved"
	}
	return ""
}

// GitHubSecret is a secret as GitHub lists it: never with its value.
type GitHubSecret struct {
	Name       string    `json:"name"`
	UpdatedAt  time.Time `json:"updated_at"`
	Visibility string    `json:"visibility,omitempty"`
}

func (g *GitHub) do(ctx context.Context, method, path string, body any, out any) (int, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		rd = bytes.NewReader(b)
	}
	base := g.BaseURL
	if base == "" {
		base = "https://api.github.com"
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(base, "/")+"/"+path, rd)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+g.Token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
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
		return 0, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return resp.StatusCode, &GitHubError{Status: resp.StatusCode, Message: githubMessage(data)}
	}
	if out != nil && len(data) > 0 {
		return resp.StatusCode, json.Unmarshal(data, out)
	}
	return resp.StatusCode, nil
}

// GitHubError is an error answer from GitHub.
type GitHubError struct {
	Status  int
	Message string
}

func (e *GitHubError) Error() string {
	msg := e.Message
	if e.Status == 404 {
		msg += " (repository, organization or environment not found, or the token may not manage its secrets)"
	}
	return fmt.Sprintf("GitHub: HTTP %d: %s", e.Status, msg)
}

func githubMessage(data []byte) string {
	var m struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(data, &m) == nil && m.Message != "" {
		return m.Message
	}
	return strings.TrimSpace(string(data))
}

// List returns the target's secrets (names only; GitHub never returns values).
func (g *GitHub) List(ctx context.Context, t GitHubTarget) ([]GitHubSecret, error) {
	p, err := t.path()
	if err != nil {
		return nil, err
	}
	var all []GitHubSecret
	for page := 1; ; page++ {
		var res struct {
			Total   int            `json:"total_count"`
			Secrets []GitHubSecret `json:"secrets"`
		}
		if _, err := g.do(ctx, http.MethodGet, fmt.Sprintf("%s?per_page=100&page=%d", p, page), nil, &res); err != nil {
			return nil, err
		}
		all = append(all, res.Secrets...)
		if len(res.Secrets) < 100 || len(all) >= res.Total {
			break
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Name < all[j].Name })
	return all, nil
}

// Seal encrypts value to a GitHub public key (base64, as GitHub returns it)
// with an anonymous sealed box, the format GitHub decrypts.
func Seal(publicKey, value string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(publicKey)
	if err != nil || len(raw) != 32 {
		return "", errors.New("GitHub returned an invalid public key")
	}
	var pk [32]byte
	copy(pk[:], raw)
	out, err := box.SealAnonymous(nil, []byte(value), &pk, rand.Reader)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(out), nil
}

// Set creates the secret or replaces its value. It reports whether the
// secret was created.
func (g *GitHub) Set(ctx context.Context, t GitHubTarget, name, value string) (bool, error) {
	if why := ValidGitHubName(name); why != "" {
		return false, fmt.Errorf("invalid GitHub secret name %q: %s", name, why)
	}
	p, err := t.path()
	if err != nil {
		return false, err
	}
	var key struct {
		KeyID string `json:"key_id"`
		Key   string `json:"key"`
	}
	if _, err := g.do(ctx, http.MethodGet, p+"/public-key", nil, &key); err != nil {
		return false, err
	}
	sealed, err := Seal(key.Key, value)
	if err != nil {
		return false, err
	}
	body := map[string]any{"encrypted_value": sealed, "key_id": key.KeyID}
	if t.Org != "" {
		vis := t.Visibility
		if vis == "" {
			vis = "private"
		}
		if vis != "all" && vis != "private" && vis != "selected" {
			return false, fmt.Errorf("invalid visibility %q: all, private or selected", vis)
		}
		body["visibility"] = vis
	}
	status, err := g.do(ctx, http.MethodPut, p+"/"+url.PathEscape(name), body, nil)
	if err != nil {
		return false, err
	}
	return status == http.StatusCreated, nil
}

// Delete removes the secret.
func (g *GitHub) Delete(ctx context.Context, t GitHubTarget, name string) error {
	p, err := t.path()
	if err != nil {
		return err
	}
	_, err = g.do(ctx, http.MethodDelete, p+"/"+url.PathEscape(name), nil, nil)
	return err
}
