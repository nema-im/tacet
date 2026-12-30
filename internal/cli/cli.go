// Package cli implements the tacet command line.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"

	"golang.org/x/term"

	"github.com/nema-im/tacet/internal/backend"
	"github.com/nema-im/tacet/internal/backend/local"
	"github.com/nema-im/tacet/internal/backend/onepassword"
	"github.com/nema-im/tacet/internal/bindings"
	"github.com/nema-im/tacet/internal/config"
	"github.com/nema-im/tacet/internal/envfmt"
	"github.com/nema-im/tacet/internal/manifest"
)

// Version is set at build time with -ldflags "-X .../cli.Version=v0.1.0".
var Version = "dev"

const usage = `tacet keeps secrets out of your repositories.

A project lists the secrets it needs in tacet.yml. Where each value lives is
decided by you, per stage, in your bindings (scheme://path). tacet resolves
them when a command starts and never writes values to disk in plain text.

Usage:
  tacet init [--project NAME] [--from .env.local]   create tacet.yml
  tacet identity                                    create or show your age identity
  tacet add KEY [--stage NAME] [--dry-run]          create a new secret in 1Password, named by your conventions,
                                                    add it to tacet.yml and link it
  tacet link KEY REF                                bind KEY to a reference, e.g. local://shared/gitlab-token
  tacet unlink KEY                                  remove a binding
  tacet ls [REF]                                    browse a backend, e.g. op://, op://Vault, op://Vault/Item (names only)
  tacet set KEY [--ref REF]                         store a value (read from stdin, hidden on a terminal)
  tacet import FILE [--prefix REF] [--dry-run]      move values from an existing .env file into the backends
  tacet check [--verify]                            compare manifest, bindings and backends (no values shown)
  tacet diff FILE...                                compare with existing .env files (no values shown)
  tacet export [--format sh|dotenv]                 print the secrets, e.g. eval "$(tacet export)"
  tacet ci ls|set|rm [NAME]                         GitLab CI/CD variables or GitHub Actions secrets (tacet ci help)
  tacet profile show|sync|check [--all]             shared facts such as a company address, written into projects as
                                                    JSON; not secret (tacet profile help)
  tacet run -- COMMAND [ARGS...]                    run a command with the secrets in its environment
  tacet lock                                        end this 1Password desktop session (macOS)
  tacet config [get|set|unset KEY [VALUE]]          your defaults: stage, op-account, projects (tacet config help)

Common flags (any command):
  --stage NAME    stage to use (default: $TACET_STAGE, else tacet config set stage, else "dev")
  -f PATH         manifest to use (default: tacet.yml here or in a parent directory)

Backends:
  local://path/to/secret          age-encrypted files in the store
  op://vault/item[/section]/field 1Password; sign in with OP_SERVICE_ACCOUNT_TOKEN,
                                  TACET_OP_TOKEN_FILE or ~/.config/tacet/op-token (0600),
                                  or the desktop app: tacet config set op-account ACCOUNT

Files:
  tacet.yml                      the secrets a project needs (committed)
  tacet.bindings.yml             which reference each secret points at, per stage (committed);
                                 link, unlink, set --ref and import write here unless --user is given
Your own files (override with TACET_HOME, TACET_BINDINGS, TACET_STORE, TACET_IDENTITY):
  ~/.config/tacet/config.yml     your settings (tacet config)
  ~/.config/tacet/bindings.yml   your bindings; they win over the project's
  ~/.config/tacet/profiles.yml   your profiles, or profiles.json (override with TACET_PROFILES)
  ~/.config/tacet/identity.txt   your age identity
  ~/.config/tacet/store/         the local encrypted store
`

// exitError ends the program with a code after its output was printed.
type exitError struct{ code int }

func (e exitError) Error() string { return fmt.Sprintf("exit status %d", e.code) }

type app struct {
	stdin  *os.File
	stdout io.Writer
	stderr io.Writer
	reg    *backend.Registry
	ctx    context.Context
}

// newRegistry is a variable so tests can swap in fake backends.
var newRegistry = func() *backend.Registry {
	reg := backend.NewRegistry()
	reg.Register(local.Scheme, func() (backend.Backend, error) {
		dir, err := config.StorePath()
		if err != nil {
			return nil, err
		}
		id, err := config.IdentityPath()
		if err != nil {
			return nil, err
		}
		return local.New(dir, id), nil
	})
	reg.Register(onepassword.Scheme, func() (backend.Backend, error) {
		return onepassword.New(Version), nil
	})
	return reg
}

// Main runs tacet with args (without the program name) and returns the exit code.
func Main(args []string) int {
	if len(args) == 1 && args[0] == "__op-session" {
		if err := onepassword.ServeSession(Version); err != nil {
			return 1
		}
		return 0
	}
	return run(args, os.Stdin, os.Stdout, os.Stderr)
}

func run(args []string, stdin *os.File, stdout, stderr io.Writer) int {
	a := &app{stdin: stdin, stdout: stdout, stderr: stderr, reg: newRegistry(), ctx: context.Background()}
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	cmd, rest := args[0], args[1:]
	var err error
	switch cmd {
	case "init":
		err = a.cmdInit(rest)
	case "identity":
		err = a.cmdIdentity(rest)
	case "add":
		err = a.cmdAdd(rest)
	case "link":
		err = a.cmdLink(rest)
	case "unlink":
		err = a.cmdUnlink(rest)
	case "ls":
		err = a.cmdLs(rest)
	case "set":
		err = a.cmdSet(rest)
	case "import":
		err = a.cmdImport(rest)
	case "check":
		err = a.cmdCheck(rest)
	case "diff":
		err = a.cmdDiff(rest)
	case "ci":
		err = a.cmdCI(rest)
	case "profile":
		err = a.cmdProfile(rest)
	case "lock":
		if len(rest) != 0 {
			err = errors.New("usage: tacet lock")
		} else {
			err = onepassword.Lock()
		}
	case "config":
		err = a.cmdConfig(rest)
	case "export":
		err = a.cmdExport(rest)
	case "run":
		err = a.cmdRun(rest)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	case "version", "--version":
		fmt.Fprintln(stdout, "tacet", Version)
		return 0
	default:
		fmt.Fprintf(stderr, "tacet: unknown command %q\n\n%s", cmd, usage)
		return 2
	}
	if err != nil {
		var ee exitError
		if errors.As(err, &ee) {
			return ee.code
		}
		if errors.Is(err, flag.ErrHelp) {
			return 2
		}
		fmt.Fprintln(stderr, "tacet:", err)
		return 1
	}
	return 0
}

// common holds the flags every command accepts.
type common struct {
	stage    string
	manifest string
	user     bool
}

func (a *app) flags(name string) (*flag.FlagSet, *common) {
	fs := flag.NewFlagSet("tacet "+name, flag.ContinueOnError)
	fs.SetOutput(a.stderr)
	c := &common{}
	fs.StringVar(&c.stage, "stage", "", "stage to use")
	fs.StringVar(&c.manifest, "f", "", "manifest path")
	fs.BoolVar(&c.user, "user", false, "write bindings to your own file instead of the project's "+bindings.ProjectFileName)
	return fs, c
}

// parse allows flags before and after positional arguments.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

// project is what most commands work on.
type project struct {
	m     *manifest.Manifest
	b     *bindings.Layered
	stage string
}

func (a *app) load(c *common) (*project, error) {
	path := c.manifest
	if path == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		if path, err = manifest.Find(wd); err != nil {
			return nil, err
		}
	}
	m, err := manifest.Load(path)
	if err != nil {
		return nil, err
	}
	bp, err := config.BindingsPath()
	if err != nil {
		return nil, err
	}
	user, err := bindings.Load(bp)
	if err != nil {
		return nil, err
	}
	proj, err := bindings.LoadProject(filepath.Join(filepath.Dir(path), bindings.ProjectFileName))
	if err != nil {
		return nil, err
	}
	b := &bindings.Layered{User: user, Project: proj, ToUser: c.user}
	return &project{m: m, b: b, stage: config.Stage(c.stage)}, nil
}

func (a *app) cmdInit(args []string) error {
	fs, c := a.flags("init")
	name := fs.String("project", "", "project name (default: directory name)")
	from := fs.String("from", "", "take secret names (not values) from this .env file")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	path := c.manifest
	if path == "" {
		path = manifest.FileName
	}
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s already exists", path)
	}
	m := &manifest.Manifest{Version: manifest.Version, Project: *name, Secrets: map[string]*manifest.Secret{}}
	if m.Project == "" {
		abs, err := filepath.Abs(filepath.Dir(path))
		if err != nil {
			return err
		}
		m.Project = filepath.Base(abs)
	}
	if *from != "" {
		f, err := os.Open(*from)
		if err != nil {
			return err
		}
		env, err := envfmt.ParseDotenv(f)
		f.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", *from, err)
		}
		for k := range env {
			if manifest.ValidKey(k) {
				m.Secrets[k] = &manifest.Secret{}
			}
		}
	}
	data, err := m.Marshal()
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "wrote %s for project %s with %d secret(s)\n", path, m.Project, len(m.Secrets))
	if *from != "" {
		fmt.Fprintln(a.stdout, "it lists every name from the file; remove what is configuration rather than a secret")
	}
	return nil
}

func (a *app) cmdIdentity(args []string) error {
	fs, _ := a.flags("identity")
	classic := fs.Bool("classic", false, "create a classic X25519 identity (only to join a store whose recipients are all classic)")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	path, err := config.IdentityPath()
	if err != nil {
		return err
	}
	rcp, created, err := local.LoadOrCreateIdentity(path, *classic)
	if err != nil {
		return err
	}
	if created {
		fmt.Fprintf(a.stderr, "created %s (keep it private)\n", path)
	}
	fmt.Fprintln(a.stdout, rcp)
	return nil
}

func (a *app) parseRef(s string) (backend.Ref, error) {
	ref, err := backend.ParseRef(s)
	if err != nil {
		return ref, err
	}
	if !a.reg.Known(ref.Scheme) {
		return ref, fmt.Errorf("unknown backend %q (available: %s)", ref.Scheme, strings.Join(a.reg.Schemes(), ", "))
	}
	return ref, nil
}

func (a *app) cmdLink(args []string) error {
	fs, c := a.flags("link")
	force := fs.Bool("force", false, "link a key that is not in the manifest")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return errors.New("usage: tacet link KEY REF")
	}
	key, raw := pos[0], pos[1]
	p, err := a.load(c)
	if err != nil {
		return err
	}
	if _, ok := p.m.Secrets[key]; !ok && !*force {
		return fmt.Errorf("%s is not in %s (add it there, or use --force)", key, p.m.Path)
	}
	ref, err := a.parseRef(raw)
	if err != nil {
		return err
	}
	p.b.Set(p.m.Project, p.stage, key, ref.String())
	if err := p.b.Save(); err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "%s → %s (%s, %s) in %s\n", key, ref, p.m.Project, p.stage, p.b.Path())
	return nil
}

func (a *app) cmdUnlink(args []string) error {
	fs, c := a.flags("unlink")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: tacet unlink KEY")
	}
	p, err := a.load(c)
	if err != nil {
		return err
	}
	if !p.b.Delete(p.m.Project, p.stage, pos[0]) {
		return fmt.Errorf("%s is not linked in %s, %s", pos[0], p.m.Project, p.stage)
	}
	if err := p.b.Save(); err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "unlinked %s (%s, %s); the value itself was not deleted\n", pos[0], p.m.Project, p.stage)
	return nil
}

func (a *app) cmdLs(args []string) error {
	fs, _ := a.flags("ls")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		for _, s := range a.reg.Schemes() {
			fmt.Fprintf(a.stdout, "%s://\n", s)
		}
		return nil
	}
	if len(pos) > 1 {
		return errors.New("usage: tacet ls [REF]")
	}
	scheme, prefix, ok := strings.Cut(pos[0], "://")
	if !ok {
		return fmt.Errorf("invalid reference %q: expected scheme:// or scheme://path", pos[0])
	}
	be, err := a.reg.ForScheme(scheme)
	if err != nil {
		return err
	}
	l, ok := be.(backend.Lister)
	if !ok {
		return fmt.Errorf("backend %s cannot list", scheme)
	}
	names, err := l.List(a.ctx, prefix)
	if err != nil {
		return err
	}
	for _, n := range names {
		fmt.Fprintln(a.stdout, n)
	}
	return nil
}

func (a *app) readValue(key string) ([]byte, error) {
	fd := int(a.stdin.Fd())
	var v []byte
	if term.IsTerminal(fd) {
		fmt.Fprintf(a.stderr, "value for %s: ", key)
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(a.stderr)
		if err != nil {
			return nil, err
		}
		v = b
	} else {
		b, err := io.ReadAll(io.LimitReader(a.stdin, 1<<20+1))
		if err != nil {
			return nil, err
		}
		if len(b) > 1<<20 {
			return nil, errors.New("value larger than 1 MiB")
		}
		v = b
		if n := len(v); n > 0 && v[n-1] == '\n' {
			v = v[:n-1]
			if n := len(v); n > 0 && v[n-1] == '\r' {
				v = v[:n-1]
			}
		}
	}
	if len(v) == 0 {
		return nil, errors.New("empty value, nothing stored")
	}
	return v, nil
}

func (a *app) cmdSet(args []string) error {
	fs, c := a.flags("set")
	rawRef := fs.String("ref", "", "link KEY to this reference first")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: tacet set KEY [--ref REF]")
	}
	key := pos[0]
	p, err := a.load(c)
	if err != nil {
		return err
	}
	if _, ok := p.m.Secrets[key]; !ok {
		return fmt.Errorf("%s is not in %s", key, p.m.Path)
	}
	linked := false
	if *rawRef != "" {
		ref, err := a.parseRef(*rawRef)
		if err != nil {
			return err
		}
		p.b.Set(p.m.Project, p.stage, key, ref.String())
		linked = true
	}
	raw, ok := p.b.Get(p.m.Project, p.stage, key)
	if !ok {
		return fmt.Errorf("%s is not linked in %s, %s (use --ref REF or `tacet link`)", key, p.m.Project, p.stage)
	}
	ref, err := a.parseRef(raw)
	if err != nil {
		return err
	}
	be, err := a.reg.For(ref)
	if err != nil {
		return err
	}
	v, err := a.readValue(key)
	if err != nil {
		return err
	}
	if err := be.Set(a.ctx, ref, v); err != nil {
		return err
	}
	if linked {
		if err := p.b.Save(); err != nil {
			return err
		}
	}
	fmt.Fprintf(a.stdout, "stored %s in %s\n", key, ref)
	return nil
}

func (a *app) cmdImport(args []string) error {
	fs, c := a.flags("import")
	prefix := fs.String("prefix", "", "link unlinked keys to PREFIX/KEY, e.g. local://nema/slack/prod")
	dry := fs.Bool("dry-run", false, "only show what would happen")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: tacet import FILE [--prefix REF] [--dry-run]")
	}
	p, err := a.load(c)
	if err != nil {
		return err
	}
	f, err := os.Open(pos[0])
	if err != nil {
		return err
	}
	env, err := envfmt.ParseDotenv(f)
	f.Close()
	if err != nil {
		return fmt.Errorf("%s: %w", pos[0], err)
	}
	if *prefix != "" && !strings.HasSuffix(*prefix, "/") && !strings.HasSuffix(*prefix, "://") {
		*prefix += "/"
	}

	var failed []string
	changed := false
	imported := 0
	for _, key := range p.m.KeysFor(p.stage) {
		val, ok := env[key]
		if !ok {
			continue
		}
		if val == "" {
			fmt.Fprintf(a.stdout, "  skip   %s: empty in %s\n", key, pos[0])
			continue
		}
		raw, linked := p.b.Get(p.m.Project, p.stage, key)
		if !linked {
			if *prefix == "" {
				fmt.Fprintf(a.stdout, "  skip   %s: not linked (use --prefix or `tacet link`)\n", key)
				continue
			}
			raw = *prefix + key
		}
		ref, err := a.parseRef(raw)
		if err != nil {
			fmt.Fprintf(a.stdout, "  error  %s: %v\n", key, err)
			failed = append(failed, key)
			continue
		}
		if *dry {
			fmt.Fprintf(a.stdout, "  would  %s → %s\n", key, ref)
			continue
		}
		be, err := a.reg.For(ref)
		if err == nil {
			err = be.Set(a.ctx, ref, []byte(val))
		}
		if err != nil {
			fmt.Fprintf(a.stdout, "  error  %s: %v\n", key, err)
			failed = append(failed, key)
			continue
		}
		if !linked {
			p.b.Set(p.m.Project, p.stage, key, ref.String())
			changed = true
		}
		imported++
		fmt.Fprintf(a.stdout, "  stored %s → %s\n", key, ref)
	}
	if changed {
		if err := p.b.Save(); err != nil {
			return err
		}
	}
	ignored := 0
	for k := range env {
		if _, ok := p.m.Secrets[k]; !ok {
			ignored++
		}
	}
	if ignored > 0 {
		fmt.Fprintf(a.stdout, "%d name(s) in %s are not in the manifest and were ignored\n", ignored, pos[0])
	}
	if !*dry {
		fmt.Fprintf(a.stdout, "%d secret(s) imported into %s, %s; %s can be deleted once `tacet check` passes\n", imported, p.m.Project, p.stage, pos[0])
	}
	if len(failed) > 0 {
		return fmt.Errorf("failed: %s", strings.Join(failed, ", "))
	}
	return nil
}

func (a *app) cmdCheck(args []string) error {
	fs, c := a.flags("check")
	verify := fs.Bool("verify", false, "decrypt every value to prove it can be read (values are not shown)")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	p, err := a.load(c)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "%s (stage %s)\n", p.m.Project, p.stage)
	tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	problems := 0
	for _, key := range p.m.KeysFor(p.stage) {
		sec := p.m.Secrets[key]
		raw, ok := p.b.Get(p.m.Project, p.stage, key)
		if !ok {
			if sec.Optional {
				fmt.Fprintf(tw, "  -\t%s\toptional, not linked\n", key)
			} else {
				fmt.Fprintf(tw, "  ✗\t%s\tnot linked\n", key)
				problems++
			}
			continue
		}
		status, good := a.probe(raw, *verify)
		mark := "✓"
		if !good {
			if sec.Optional {
				mark = "-"
			} else {
				mark = "✗"
				problems++
			}
		}
		if p.b.Source(p.m.Project, p.stage, key) == "user" {
			status += "  [your bindings]"
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\n", mark, key, status)
	}
	for _, key := range p.b.Keys(p.m.Project, p.stage) {
		if _, ok := p.m.Secrets[key]; !ok {
			fmt.Fprintf(tw, "  ?\t%s\tlinked, but not in the manifest\n", key)
		}
	}
	tw.Flush()
	if problems > 0 {
		fmt.Fprintf(a.stdout, "%d required secret(s) not ready\n", problems)
		return exitError{1}
	}
	fmt.Fprintln(a.stdout, "all required secrets are ready")
	return nil
}

// probe reports the state of one reference without revealing its value.
func (a *app) probe(raw string, verify bool) (string, bool) {
	ref, err := a.parseRef(raw)
	if err != nil {
		return err.Error(), false
	}
	be, err := a.reg.For(ref)
	if err != nil {
		return fmt.Sprintf("%s: %v", ref, err), false
	}
	if verify {
		_, err := be.Get(a.ctx, ref)
		switch {
		case errors.Is(err, backend.ErrNotFound):
			return err.Error(), false
		case err != nil:
			return fmt.Sprintf("%s: %v", ref, err), false
		}
		return ref.String() + " (readable)", true
	}
	ok, err := be.Exists(a.ctx, ref)
	if err != nil {
		return fmt.Sprintf("%s: %v", ref, err), false
	}
	if !ok {
		return fmt.Sprintf("%s: no value stored", ref), false
	}
	return ref.String(), true
}

// resolve reads every linked secret of the project. Missing required
// secrets are reported together by name.
func (a *app) resolve(p *project) (map[string]string, error) {
	env := map[string]string{}
	var missing []string
	for _, key := range p.m.KeysFor(p.stage) {
		sec := p.m.Secrets[key]
		raw, ok := p.b.Get(p.m.Project, p.stage, key)
		if !ok {
			if !sec.Optional {
				missing = append(missing, key)
			}
			continue
		}
		ref, err := a.parseRef(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		be, err := a.reg.For(ref)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		v, err := be.Get(a.ctx, ref)
		if errors.Is(err, backend.ErrNotFound) {
			if !sec.Optional {
				missing = append(missing, key)
			}
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		env[key] = string(v)
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, fmt.Errorf("%s (%s): missing %s; see `tacet check`", p.m.Project, p.stage, strings.Join(missing, ", "))
	}
	return env, nil
}

func (a *app) cmdExport(args []string) error {
	fs, c := a.flags("export")
	format := fs.String("format", "sh", "sh or dotenv")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	if *format != "sh" && *format != "dotenv" {
		return fmt.Errorf("unknown format %q (sh or dotenv)", *format)
	}
	p, err := a.load(c)
	if err != nil {
		return err
	}
	env, err := a.resolve(p)
	if err != nil {
		return err
	}
	if *format == "dotenv" {
		return envfmt.WriteDotenv(a.stdout, env)
	}
	return envfmt.WriteSh(a.stdout, env)
}

func (a *app) cmdRun(args []string) error {
	var cmd []string
	for i, s := range args {
		if s == "--" {
			cmd = args[i+1:]
			args = args[:i]
			break
		}
	}
	fs, c := a.flags("run")
	if pos, err := parse(fs, args); err != nil {
		return err
	} else if len(pos) > 0 || len(cmd) == 0 {
		return errors.New("usage: tacet run [--stage NAME] -- COMMAND [ARGS...]")
	}
	p, err := a.load(c)
	if err != nil {
		return err
	}
	env, err := a.resolve(p)
	if err != nil {
		return err
	}
	return execWith(cmd, mergeEnv(os.Environ(), env))
}

// mergeEnv returns base with every key of extra set to its value.
func mergeEnv(base []string, extra map[string]string) []string {
	out := make([]string, 0, len(base)+len(extra))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if _, ok := extra[k]; ok {
			continue
		}
		out = append(out, kv)
	}
	keys := make([]string, 0, len(extra))
	for k := range extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+"="+extra[k])
	}
	return out
}
