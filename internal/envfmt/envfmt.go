// Package envfmt writes secrets for shells and env files and reads existing
// .env files for import.
package envfmt

import (
	"bufio"
	"fmt"
	"io"
	"sort"
	"strings"
)

// ShellQuote quotes s for POSIX shells.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func sortedKeys(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// WriteSh writes `export KEY='value'` lines, meant for eval "$(tacet export)".
func WriteSh(w io.Writer, env map[string]string) error {
	for _, k := range sortedKeys(env) {
		if _, err := fmt.Fprintf(w, "export %s=%s\n", k, ShellQuote(env[k])); err != nil {
			return err
		}
	}
	return nil
}

// WriteDotenv writes KEY='value' lines. Single quotes keep values literal in
// docker compose env files; a value containing a single quote or a newline
// cannot be written that way and is refused rather than written wrongly.
func WriteDotenv(w io.Writer, env map[string]string) error {
	for _, k := range sortedKeys(env) {
		if strings.ContainsAny(env[k], "'\n\r") {
			return fmt.Errorf("%s contains a quote or newline and cannot be written as dotenv; use --format sh or `tacet run`", k)
		}
	}
	for _, k := range sortedKeys(env) {
		if _, err := fmt.Fprintf(w, "%s='%s'\n", k, env[k]); err != nil {
			return err
		}
	}
	return nil
}

// ParseDotenv reads KEY=VALUE lines as found in .env files. It understands
// comments, blank lines, an `export ` prefix and single or double quoted
// values. Unquoted values are taken as they are, up to the end of the line.
func ParseDotenv(r io.Reader) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		i := strings.IndexByte(line, '=')
		if i <= 0 {
			return nil, fmt.Errorf("line %d: expected KEY=VALUE", n)
		}
		key := strings.TrimSpace(line[:i])
		val := strings.TrimSpace(line[i+1:])
		switch {
		case len(val) >= 2 && val[0] == '\'' && val[len(val)-1] == '\'':
			val = val[1 : len(val)-1]
		case len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"':
			val = unescapeDouble(val[1 : len(val)-1])
		}
		out[key] = val
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func unescapeDouble(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			default:
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
