package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type env struct {
	t   *testing.T
	dir string
}

func setup(t *testing.T) *env {
	t.Helper()
	home := t.TempDir()
	t.Setenv("TACET_HOME", home)
	for _, k := range []string{"TACET_BINDINGS", "TACET_STORE", "TACET_IDENTITY", "TACET_STAGE", "TACET_OP_ACCOUNT", "OP_ACCOUNT", "TACET_PROFILES", "TACET_PROJECTS"} {
		t.Setenv(k, "")
	}
	dir := t.TempDir()
	wd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(wd) })
	return &env{t: t, dir: dir}
}

// tacet runs a command with stdin and returns stdout, stderr and the code.
func (e *env) tacet(stdin string, args ...string) (string, string, int) {
	e.t.Helper()
	in, err := os.CreateTemp(e.t.TempDir(), "stdin")
	if err != nil {
		e.t.Fatal(err)
	}
	in.WriteString(stdin)
	in.Seek(0, 0)
	defer in.Close()
	var out, errb bytes.Buffer
	code := run(args, in, &out, &errb)
	return out.String(), errb.String(), code
}

func (e *env) ok(stdin string, args ...string) string {
	e.t.Helper()
	out, errOut, code := e.tacet(stdin, args...)
	if code != 0 {
		e.t.Fatalf("tacet %s: exit %d\n%s%s", strings.Join(args, " "), code, out, errOut)
	}
	return out
}

func TestWorkflow(t *testing.T) {
	e := setup(t)
	os.WriteFile(filepath.Join(e.dir, ".env.local"), []byte("TOKEN=from-file\nPORT=3000\nOPT=\n"), 0o600)

	e.ok("", "init", "--project", "nema/slack", "--from", ".env.local")
	// keep only real secrets in the manifest
	os.WriteFile(filepath.Join(e.dir, "tacet.yml"), []byte("version: 1\nproject: nema/slack\nsecrets:\n  TOKEN: {}\n  OTHER: {}\n  OPT: {optional: true}\n"), 0o644)

	if rcp := e.ok("", "identity"); !strings.HasPrefix(rcp, "age1pq1") {
		t.Fatalf("identity = %q", rcp)
	}

	out, _, code := e.tacet("", "check", "--stage", "prod")
	if code != 1 || !strings.Contains(out, "not linked") {
		t.Fatalf("check before setup: exit %d\n%s", code, out)
	}

	out = e.ok("", "import", ".env.local", "--stage", "prod", "--prefix", "local://nema/slack/prod")
	if strings.Contains(out, "from-file") {
		t.Fatal("import printed a value")
	}
	if !strings.Contains(out, "stored TOKEN → local://nema/slack/prod/TOKEN") || !strings.Contains(out, "1 name(s)") {
		t.Fatalf("import output:\n%s", out)
	}

	e.ok("o'ther\n", "set", "OTHER", "--stage", "prod", "--ref", "local://shared/other")

	out = e.ok("", "check", "--stage", "prod", "--verify")
	if !strings.Contains(out, "all required secrets are ready") || strings.Contains(out, "from-file") {
		t.Fatalf("check:\n%s", out)
	}

	out = e.ok("", "export", "--stage", "prod")
	if out != "export OTHER='o'\\''ther'\nexport TOKEN='from-file'\n" {
		t.Fatalf("export = %q", out)
	}

	// other stage is untouched
	if _, _, code := e.tacet("", "export", "--stage", "dev"); code == 0 {
		t.Fatal("dev stage should be missing secrets")
	}

	e.ok("", "unlink", "OTHER", "--stage", "prod")
	if _, errOut, code := e.tacet("", "export", "--stage", "prod"); code == 0 || !strings.Contains(errOut, "missing OTHER") {
		t.Fatalf("after unlink: exit %d %s", code, errOut)
	}
}

func TestLinkValidates(t *testing.T) {
	e := setup(t)
	os.WriteFile(filepath.Join(e.dir, "tacet.yml"), []byte("version: 1\nproject: p\nsecrets:\n  A: {}\n"), 0o644)
	if _, _, code := e.tacet("", "link", "B", "local://x"); code == 0 {
		t.Error("linked a key that is not in the manifest")
	}
	if _, errOut, code := e.tacet("", "link", "A", "vault://x"); code == 0 || !strings.Contains(errOut, "unknown backend") {
		t.Errorf("unknown scheme accepted: %s", errOut)
	}
	e.ok("", "link", "A", "local://x")
}

func TestMergeEnv(t *testing.T) {
	got := mergeEnv([]string{"A=1", "B=2"}, map[string]string{"B": "x", "C": "y"})
	if strings.Join(got, ",") != "A=1,B=x,C=y" {
		t.Fatalf("got %v", got)
	}
}
