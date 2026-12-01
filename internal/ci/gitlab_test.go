package ci

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeGitLab keeps variables per target path and records what it was sent.
type fakeGitLab struct {
	vars  map[string]map[string]map[string]any // path → key → fields
	calls []string
}

func (f *fakeGitLab) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("PRIVATE-TOKEN") != "tok" {
		w.WriteHeader(401)
		w.Write([]byte(`{"message":"401 Unauthorized"}`))
		return
	}
	// RawPath keeps %2F; /api/v4/groups/nema/variables[/KEY]
	p := strings.TrimPrefix(r.URL.EscapedPath(), "/api/v4/")
	parts := strings.Split(p, "/")
	target := parts[0] + "/" + parts[1]
	f.calls = append(f.calls, r.Method+" "+p)
	if f.vars[target] == nil {
		f.vars[target] = map[string]map[string]any{}
	}
	switch {
	case r.Method == "GET":
		if r.URL.Query().Get("page") != "1" {
			w.Write([]byte("[]"))
			return
		}
		var out []map[string]any
		for _, v := range f.vars[target] {
			c := map[string]any{}
			for k, x := range v {
				if k != "value" {
					c[k] = x
				}
			}
			out = append(out, c)
		}
		json.NewEncoder(w).Encode(out)
	case r.Method == "POST" || r.Method == "PUT":
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if body["masked"] == true && len(body["value"].(string)) < 8 {
			w.WriteHeader(400)
			w.Write([]byte(`{"message":{"value":["is invalid"]}}`))
			return
		}
		if r.Method == "POST" && body["masked_and_hidden"] == true {
			body["hidden"] = true
		}
		f.vars[target][body["key"].(string)] = body
		w.WriteHeader(201)
		w.Write([]byte("{}"))
	case r.Method == "DELETE":
		delete(f.vars[target], parts[len(parts)-1])
		w.WriteHeader(204)
	}
}

func TestGitLab(t *testing.T) {
	f := &fakeGitLab{vars: map[string]map[string]map[string]any{}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	g := &GitLab{BaseURL: srv.URL, Token: "tok"}
	ctx := context.Background()
	grp := Target{Group: "nema"}
	opts := Options{Protected: true, Masked: true, Raw: true}

	created, err := g.Set(ctx, grp, "OP_SERVICE_ACCOUNT_TOKEN", "ops_0123456789", opts)
	if err != nil || !created {
		t.Fatalf("create: %v %v", created, err)
	}
	created, err = g.Set(ctx, grp, "OP_SERVICE_ACCOUNT_TOKEN", "ops_rotated_value", opts)
	if err != nil || created {
		t.Fatalf("update: %v %v", created, err)
	}
	v := f.vars["groups/nema"]["OP_SERVICE_ACCOUNT_TOKEN"]
	if v["value"] != "ops_rotated_value" || v["protected"] != true || v["environment_scope"] != "*" {
		t.Fatalf("stored: %v", v)
	}
	vs, err := g.List(ctx, grp)
	if err != nil || len(vs) != 1 || vs[0].Key != "OP_SERVICE_ACCOUNT_TOKEN" || !vs[0].Masked {
		t.Fatalf("list: %+v %v", vs, err)
	}

	proj := Target{Project: "nema/modules/slack"}
	if _, err := g.Set(ctx, proj, "SHORT", "abc", opts); err == nil || !strings.Contains(err.Error(), "400") || strings.Contains(err.Error(), "abc") {
		t.Fatalf("unmaskable: %v", err)
	}
	if _, err := g.Set(ctx, proj, "SHORT", "abc", Options{}); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.vars["projects/nema%2Fmodules%2Fslack"]["SHORT"]; !ok {
		t.Fatalf("project path not escaped: %v", f.calls)
	}
	if err := g.Delete(ctx, proj, "SHORT", ""); err != nil {
		t.Fatal(err)
	}
	bad := &GitLab{BaseURL: srv.URL, Token: "nope"}
	if _, err := bad.List(ctx, grp); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("auth: %v", err)
	}
	if _, err := g.List(ctx, Target{}); err == nil {
		t.Fatal("empty target must fail")
	}
}

func TestMaskable(t *testing.T) {
	for v, ok := range map[string]bool{"ops_0123456789": true, "short": false, "with space x": false, "two\nlines!": false} {
		if (Maskable(v) == "") != ok {
			t.Errorf("%q: %q", v, Maskable(v))
		}
	}
}
