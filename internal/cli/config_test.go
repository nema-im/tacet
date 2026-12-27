package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nema-im/tacet/internal/config"
)

func TestConfig(t *testing.T) {
	e := setup(t)
	out := e.ok("", "config")
	if !strings.Contains(out, "stage") || !strings.Contains(out, "(default)") || !strings.Contains(out, "op-account") {
		t.Fatalf("config:\n%s", out)
	}
	if got := strings.TrimSpace(e.ok("", "config", "get", "stage")); got != "dev" {
		t.Fatalf("default stage %q", got)
	}
	if _, _, code := e.tacet("", "config", "get", "op-account"); code != 1 {
		t.Fatalf("unset op-account: exit %d", code)
	}

	e.ok("", "config", "set", "stage", "staging")
	e.ok("", "config", "set", "op-account", "my.1password.eu")
	if config.Stage("") != "staging" || config.Stage("prod") != "prod" {
		t.Fatalf("Stage: %q / %q", config.Stage(""), config.Stage("prod"))
	}
	if config.OPAccount() != "my.1password.eu" {
		t.Fatalf("OPAccount %q", config.OPAccount())
	}
	home := os.Getenv("TACET_HOME")
	fi, err := os.Stat(filepath.Join(home, "config.yml"))
	if err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600) {
		t.Fatalf("config.yml: %v %v", fi, err)
	}

	// The environment wins and `tacet config` says so.
	t.Setenv("TACET_STAGE", "ci")
	if config.Stage("") != "ci" {
		t.Fatalf("env stage lost: %q", config.Stage(""))
	}
	if out := e.ok("", "config"); !strings.Contains(out, "$TACET_STAGE, overrides config") {
		t.Fatalf("config:\n%s", out)
	}
	_, errOut, _ := e.tacet("", "config", "set", "stage", "dev")
	if !strings.Contains(errOut, "TACET_STAGE") {
		t.Fatalf("no note about the env: %q", errOut)
	}
	t.Setenv("TACET_STAGE", "")

	e.ok("", "config", "unset", "stage")
	if got := strings.TrimSpace(e.ok("", "config", "get", "stage")); got != "dev" {
		t.Fatalf("after unset %q", got)
	}
	for _, bad := range [][]string{{"config", "set", "nope", "x"}, {"config", "set", "stage", " "}, {"config", "frob"}} {
		if _, _, code := e.tacet("", bad...); code == 0 {
			t.Fatalf("%v accepted", bad)
		}
	}
}

func TestConfigStageUsedByCommands(t *testing.T) {
	e := setup(t)
	os.WriteFile("tacet.yml", []byte("version: 1\nproject: p\nsecrets:\n  A: {stages: [staging]}\n"), 0o644)
	e.ok("", "config", "set", "stage", "staging")
	out, _, _ := e.tacet("", "check")
	if !strings.Contains(out, "staging") {
		t.Fatalf("check did not use the configured stage:\n%s", out)
	}
}
