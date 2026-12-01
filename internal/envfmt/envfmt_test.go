package envfmt

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
)

func TestParseDotenv(t *testing.T) {
	env, err := ParseDotenv(strings.NewReader(`
# comment
A=plain value
export B=b
C='single # kept'
D="line\nnext \"q\""
E=
`))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"A": "plain value", "B": "b", "C": "single # kept", "D": "line\nnext \"q\"", "E": ""}
	for k, v := range want {
		if env[k] != v {
			t.Errorf("%s = %q, want %q", k, env[k], v)
		}
	}
	if _, err := ParseDotenv(strings.NewReader("novalue\n")); err == nil {
		t.Error("expected an error for a line without =")
	}
}

// The shell output must give back exactly the stored values.
func TestWriteShRoundTripsThroughSh(t *testing.T) {
	env := map[string]string{"A": `it's $HOME "quoted" \ and ` + "`cmd`", "B": "multi\nline"}
	var buf bytes.Buffer
	if err := WriteSh(&buf, env); err != nil {
		t.Fatal(err)
	}
	script := buf.String() + `printf '%s|%s' "$A" "$B"`
	out, err := exec.Command("sh", "-c", script).Output()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(out), env["A"]+"|"+env["B"]; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestWriteDotenvRefusesWhatItCannotQuote(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteDotenv(&buf, map[string]string{"A": "it's"}); err == nil {
		t.Fatal("expected an error")
	}
	buf.Reset()
	if err := WriteDotenv(&buf, map[string]string{"A": "x$y"}); err != nil || buf.String() != "A='x$y'\n" {
		t.Fatalf("got %q, %v", buf.String(), err)
	}
}
