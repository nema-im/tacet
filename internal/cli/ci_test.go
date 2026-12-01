package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCI(t *testing.T) {
	e := setup(t)
	f := withFakeOP(t)
	f.values["Infra/GitLab Token (nema)/token"] = "glpat-nema"
	f.values["Infra/SA (nema-ci)/credential"] = "ops_secret_token_value"

	got := map[string]map[string]any{} // path → body
	var tokens []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokens = append(tokens, r.Header.Get("PRIVATE-TOKEN"))
		switch r.Method {
		case "GET":
			w.Write([]byte(`[{"key":"OLD","protected":true,"masked":true,"hidden":true,"environment_scope":"*"}]`))
		case "POST":
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			got[r.URL.EscapedPath()] = b
			w.WriteHeader(201)
			w.Write([]byte("{}"))
		}
	}))
	defer srv.Close()

	conv := filepath.Join(e.dir, "conv.yml")
	os.WriteFile(conv, []byte(testConventions+"ci:\n  gitlab:\n    url: "+srv.URL+"\n    token: \"op://Infra/GitLab Token ({group})/token\"\n"), 0o644)
	t.Setenv("TACET_CONVENTIONS", conv)
	t.Setenv("TACET_GITLAB_URL", "")
	t.Setenv("TACET_GITLAB_TOKEN", "")
	os.WriteFile(filepath.Join(e.dir, "tacet.yml"), []byte("version: 1\nproject: nema/modules/slack\nsecrets:\n  BOT: {}\n"), 0o644)

	out := e.ok("", "ci", "set", "OP_SERVICE_ACCOUNT_TOKEN", "--group", "nema", "--from", "op://Infra/SA (nema-ci)/credential")
	if strings.Contains(out, "ops_secret") || !strings.Contains(out, "created OP_SERVICE_ACCOUNT_TOKEN in group nema") || !strings.Contains(out, "masked, hidden, protected") {
		t.Fatalf("set:\n%s", out)
	}
	b := got["/api/v4/groups/nema/variables"]
	if b["value"] != "ops_secret_token_value" || b["masked"] != true || b["protected"] != true || b["raw"] != true {
		t.Fatalf("sent: %v", b)
	}
	if tokens[0] != "glpat-nema" {
		t.Fatalf("token: %v", tokens)
	}

	// default target: the manifest's project; value from the binding
	f.values["Nema Server/bot/token"] = "xoxb-12345678"
	e.ok("", "link", "BOT", "op://Nema Server/bot/token", "--stage", "prod")
	out = e.ok("", "ci", "set", "BOT", "--stage", "prod", "--no-protect")
	if !strings.Contains(out, "project nema/modules/slack") || got["/api/v4/projects/nema%2Fmodules%2Fslack/variables"]["protected"] != false {
		t.Fatalf("project set:\n%s\n%v", out, got)
	}

	out = e.ok("", "ci", "ls", "--group", "nema")
	if !strings.Contains(out, "OLD") || !strings.Contains(out, "protected, masked, hidden") {
		t.Fatalf("ls:\n%s", out)
	}

	f.values["Infra/short/x"] = "abc"
	if _, errOut, code := e.tacet("", "ci", "set", "X", "--group", "nema", "--from", "op://Infra/short/x"); code == 0 || !strings.Contains(errOut, "cannot mask") || strings.Contains(errOut, "abc") {
		t.Fatalf("unmaskable: %d %s", code, errOut)
	}
}
