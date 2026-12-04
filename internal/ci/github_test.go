package ci

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/crypto/nacl/box"
)

// fakeGitHub keeps secrets per path, decrypted with its own private key, so
// tests can check that GitHub would receive exactly the value.
type fakeGitHub struct {
	pub, priv *[32]byte
	secrets   map[string]map[string]string // path → name → value
	bodies    map[string]map[string]any
	calls     []string
	t         *testing.T
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &fakeGitHub{pub: pub, priv: priv, secrets: map[string]map[string]string{}, bodies: map[string]map[string]any{}, t: t}
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer tok" {
		w.WriteHeader(401)
		w.Write([]byte(`{"message":"Bad credentials"}`))
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/")
	f.calls = append(f.calls, r.Method+" "+p)
	if strings.HasPrefix(p, "repos/missing/") {
		w.WriteHeader(404)
		w.Write([]byte(`{"message":"Not Found"}`))
		return
	}
	switch {
	case r.Method == "GET" && strings.HasSuffix(p, "/public-key"):
		json.NewEncoder(w).Encode(map[string]string{"key_id": "k1", "key": base64.StdEncoding.EncodeToString(f.pub[:])})
	case r.Method == "GET":
		var out []map[string]any
		for name := range f.secrets[p] {
			out = append(out, map[string]any{"name": name, "updated_at": "2026-12-04T10:00:00Z"})
		}
		json.NewEncoder(w).Encode(map[string]any{"total_count": len(out), "secrets": out})
	case r.Method == "PUT":
		base, name := p[:strings.LastIndex(p, "/")], p[strings.LastIndex(p, "/")+1:]
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if body["key_id"] != "k1" {
			w.WriteHeader(422)
			return
		}
		sealed, _ := base64.StdEncoding.DecodeString(body["encrypted_value"].(string))
		plain, ok := box.OpenAnonymous(nil, sealed, f.pub, f.priv)
		if !ok {
			w.WriteHeader(422)
			w.Write([]byte(`{"message":"Bad encrypted value"}`))
			return
		}
		if f.secrets[base] == nil {
			f.secrets[base] = map[string]string{}
		}
		_, existed := f.secrets[base][name]
		f.secrets[base][name] = string(plain)
		f.bodies[base+"/"+name] = body
		if existed {
			w.WriteHeader(204)
		} else {
			w.WriteHeader(201)
		}
	case r.Method == "DELETE":
		base, name := p[:strings.LastIndex(p, "/")], p[strings.LastIndex(p, "/")+1:]
		delete(f.secrets[base], name)
		w.WriteHeader(204)
	}
}

func TestGitHubSetListDelete(t *testing.T) {
	f := newFakeGitHub(t)
	srv := httptest.NewServer(f)
	defer srv.Close()
	gh := &GitHub{BaseURL: srv.URL, Token: "tok"}
	ctx := context.Background()
	repo := GitHubTarget{Repo: "nema-im/tacet"}

	created, err := gh.Set(ctx, repo, "NPM_TOKEN", "s3cret-value")
	if err != nil || !created {
		t.Fatalf("Set: created=%v err=%v", created, err)
	}
	if got := f.secrets["repos/nema-im/tacet/actions/secrets"]["NPM_TOKEN"]; got != "s3cret-value" {
		t.Fatalf("GitHub decrypted %q", got)
	}
	if _, isVis := f.bodies["repos/nema-im/tacet/actions/secrets/NPM_TOKEN"]["visibility"]; isVis {
		t.Fatal("repository secrets have no visibility")
	}
	created, err = gh.Set(ctx, repo, "NPM_TOKEN", "rotated")
	if err != nil || created {
		t.Fatalf("second Set: created=%v err=%v", created, err)
	}
	ss, err := gh.List(ctx, repo)
	if err != nil || len(ss) != 1 || ss[0].Name != "NPM_TOKEN" {
		t.Fatalf("List: %v %v", ss, err)
	}
	if err := gh.Delete(ctx, repo, "NPM_TOKEN"); err != nil {
		t.Fatal(err)
	}
	if len(f.secrets["repos/nema-im/tacet/actions/secrets"]) != 0 {
		t.Fatal("not deleted")
	}
}

func TestGitHubTargets(t *testing.T) {
	f := newFakeGitHub(t)
	srv := httptest.NewServer(f)
	defer srv.Close()
	gh := &GitHub{BaseURL: srv.URL, Token: "tok"}
	ctx := context.Background()

	if _, err := gh.Set(ctx, GitHubTarget{Org: "nema-im"}, "REGISTRY", "value-1"); err != nil {
		t.Fatal(err)
	}
	if v := f.bodies["orgs/nema-im/actions/secrets/REGISTRY"]["visibility"]; v != "private" {
		t.Fatalf("org visibility %v, want private", v)
	}
	if _, err := gh.Set(ctx, GitHubTarget{Org: "nema-im", Visibility: "everyone"}, "X", "v"); err == nil {
		t.Fatal("bad visibility accepted")
	}
	if _, err := gh.Set(ctx, GitHubTarget{Repo: "nema-im/tacet", Environment: "prod"}, "DEPLOY", "value-2"); err != nil {
		t.Fatal(err)
	}
	if f.secrets["repos/nema-im/tacet/environments/prod/secrets"]["DEPLOY"] != "value-2" {
		t.Fatalf("environment secret missing: %v", f.calls)
	}
	for _, bad := range []GitHubTarget{{}, {Repo: "a/b", Org: "c"}, {Repo: "no-slash"}, {Org: "o", Environment: "prod"}} {
		if _, err := gh.Set(ctx, bad, "X", "v"); err == nil {
			t.Fatalf("target %+v accepted", bad)
		}
	}
	_, err := gh.Set(ctx, GitHubTarget{Repo: "missing/repo"}, "X", "v")
	if err == nil || !strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("404: %v", err)
	}
	gh.Token = "wrong"
	if _, err := gh.List(ctx, GitHubTarget{Repo: "nema-im/tacet"}); err == nil || !strings.Contains(err.Error(), "Bad credentials") {
		t.Fatalf("401: %v", err)
	}
}

func TestGitHubNames(t *testing.T) {
	for _, n := range []string{"NPM_TOKEN", "_X", "a1"} {
		if why := ValidGitHubName(n); why != "" {
			t.Errorf("%s: %s", n, why)
		}
	}
	for _, n := range []string{"1X", "GITHUB_TOKEN", "github_x", "A-B", ""} {
		if ValidGitHubName(n) == "" {
			t.Errorf("%q accepted", n)
		}
	}
}

func TestSealRejectsBadKey(t *testing.T) {
	if _, err := Seal("not-base64!", "v"); err == nil {
		t.Fatal("accepted")
	}
	if _, err := Seal(base64.StdEncoding.EncodeToString([]byte("short")), "v"); err == nil {
		t.Fatal("accepted short key")
	}
}
