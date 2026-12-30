package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nema-im/tacet/internal/backend"
)

const testProfiles = `version: 1
profiles:
  acme:
    name: Acme Example Ltd
    street: 1 Example Street
    city: {de: Musterstadt, en: Exampletown}
    former: [{until: "2026-01-31", find: ["9 Old Road"]}]
  other:
    name: Other Example Ltd
`

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func manifestWith(project, use string) string {
	return "version: 1\nproject: " + project + "\nsecrets:\n  A: {}\nprofile:\n  use: " + use + "\n  write: app/profile.json\n"
}

func TestProfile(t *testing.T) {
	// Profiles are public: no command may open a secret backend.
	old := newRegistry
	newRegistry = func() *backend.Registry {
		reg := backend.NewRegistry()
		for _, s := range []string{"op", "local"} {
			reg.Register(s, func() (backend.Backend, error) {
				t.Error("tacet profile opened a secret backend")
				return nil, os.ErrPermission
			})
		}
		return reg
	}
	t.Cleanup(func() { newRegistry = old })

	e := setup(t)
	write(t, "tacet.yml", manifestWith("acme/site", "acme"))
	write(t, "tacet.bindings.yml", "version: 1\nprojects:\n  acme/site:\n    dev:\n      A: op://v/i/f\n")
	if _, errOut, code := e.tacet("", "profile", "check"); code != 1 || !strings.Contains(errOut, "no profiles file") {
		t.Fatalf("without profiles: %d %s", code, errOut)
	}
	file := filepath.Join(os.Getenv("TACET_HOME"), "profiles.yml")
	write(t, file, testProfiles)

	if out, _, code := e.tacet("", "profile", "check"); code != 1 || !strings.Contains(out, "missing") {
		t.Fatalf("before sync: %d %s", code, out)
	}
	e.ok("", "profile", "sync")
	e.ok("", "profile", "check")
	data, err := os.ReadFile(filepath.Join(e.dir, "app", "profile.json"))
	if err != nil || !strings.Contains(string(data), "1 Example Street") || strings.Contains(string(data), "Old Road") {
		t.Fatalf("%v\n%s", err, data)
	}

	write(t, file, strings.ReplaceAll(testProfiles, "1 Example Street", "2 Example Street"))
	if out, _, code := e.tacet("", "profile", "check"); code != 1 || !strings.Contains(out, "out of date") {
		t.Fatalf("after a change: %d %s", code, out)
	}
	// from a subdirectory
	os.Chdir("app")
	e.ok("", "profile", "sync")
	e.ok("", "profile", "check")
	if out := e.ok("", "profile", "sync"); !strings.Contains(out, "up to date") {
		t.Fatalf("second sync: %s", out)
	}
}

func TestProfileAll(t *testing.T) {
	e := setup(t)
	write(t, filepath.Join(os.Getenv("TACET_HOME"), "profiles.yml"), testProfiles)
	write(t, "one/tacet.yml", manifestWith("acme/one", "acme"))
	write(t, "two/tacet.yml", manifestWith("acme/two", "other"))
	write(t, "plain/tacet.yml", "version: 1\nproject: acme/plain\n")
	if _, errOut, code := e.tacet("", "profile", "sync", "--all"); code != 1 || !strings.Contains(errOut, "config set projects") {
		t.Fatalf("without a projects directory: %d %s", code, errOut)
	}
	e.ok("", "config", "set", "projects", ".")

	out := e.ok("", "profile", "sync", "--all")
	if !strings.Contains(out, "acme/one") || !strings.Contains(out, "acme/two") || strings.Contains(out, "acme/plain") {
		t.Fatalf("sync --all:\n%s", out)
	}
	e.ok("", "profile", "check", "--all")
	out = e.ok("", "profile", "show", "acme")
	if !strings.Contains(out, "Acme Example Ltd") || !strings.Contains(out, `{"de":"Musterstadt","en":"Exampletown"}`) ||
		!strings.Contains(out, "acme/one") || strings.Contains(out, "acme/two") || strings.Contains(out, "Old Road") {
		t.Fatalf("show:\n%s", out)
	}

	// One project with a problem does not stop the others.
	write(t, "one/tacet.yml", manifestWith("acme/one", "nope"))
	os.Remove("two/app/profile.json")
	if out, _, code := e.tacet("", "profile", "sync", "--all"); code != 1 || !strings.Contains(out, `no profile "nope"`) {
		t.Fatalf("unknown profile: %d %s", code, out)
	}
	if _, err := os.Stat("two/app/profile.json"); err != nil {
		t.Fatal(err)
	}
	write(t, "one/tacet.yml", "version: 1\nproject: x\nnope: 1\n")
	if _, errOut, code := e.tacet("", "profile", "check", "--all"); code != 1 || !strings.Contains(errOut, "nope") {
		t.Fatalf("broken manifest: %d %s", code, errOut)
	}
}

func TestProfileUsage(t *testing.T) {
	e := setup(t)
	write(t, filepath.Join(os.Getenv("TACET_HOME"), "profiles.json"), `{"version": 1, "profiles": {"acme": {"name": "Acme Example Ltd"}}}`)
	write(t, "tacet.yml", "version: 1\nproject: p\n")
	for _, bad := range [][]string{{"profile"}, {"profile", "frob"}, {"profile", "check"}, {"profile", "sync", "x"}, {"profile", "show", "nope"}, {"profile", "check", "--all", "-f", "tacet.yml"}} {
		if _, _, code := e.tacet("", bad...); code == 0 {
			t.Errorf("%v accepted", bad)
		}
	}
	if out := e.ok("", "profile", "help"); !strings.Contains(out, "write: app/profile.json") {
		t.Fatalf("help:\n%s", out)
	}
	e.ok("", "profile", "show")
}
