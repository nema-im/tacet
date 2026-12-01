package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiff(t *testing.T) {
	e := setup(t)
	os.WriteFile(filepath.Join(e.dir, "tacet.yml"), []byte("version: 1\nproject: p\nsecrets:\n  SAME: {}\n  CHANGED: {}\n  NEW: {}\n  OPT: {optional: true}\n"), 0o644)
	os.WriteFile(filepath.Join(e.dir, ".env"), []byte("SAME=\nCHANGED=old-secret\nNEW=\n"), 0o644)
	os.WriteFile(filepath.Join(e.dir, ".env.local"), []byte("SAME=same-secret\n"), 0o600)
	e.ok("", "identity")
	e.ok("same-secret", "set", "SAME", "--stage", "prod", "--ref", "local://p/same")
	e.ok("new-secret", "set", "CHANGED", "--stage", "prod", "--ref", "local://p/changed")
	e.ok("x", "set", "NEW", "--stage", "prod", "--ref", "local://p/new")

	out, _, code := e.tacet("", "diff", ".env", ".env.local", "--stage", "prod")
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s", code, out)
	}
	for _, s := range []string{"SAME     same", "CHANGED  differs", "NEW      only in tacet", "OPT      not linked", "1 secret(s) differ"} {
		if !strings.Contains(out, s) {
			t.Errorf("missing %q in\n%s", s, out)
		}
	}
	for _, v := range []string{"same-secret", "old-secret", "new-secret"} {
		if strings.Contains(out, v) {
			t.Fatalf("diff printed a value:\n%s", out)
		}
	}

	e.ok("old-secret", "set", "CHANGED", "--stage", "prod", "--ref", "local://p/changed")
	if out := e.ok("", "diff", ".env", ".env.local", "--stage", "prod"); !strings.Contains(out, "nothing in the files is lost") {
		t.Fatalf("after fix:\n%s", out)
	}
}
