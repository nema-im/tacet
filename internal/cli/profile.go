package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/nema-im/tacet/internal/config"
	"github.com/nema-im/tacet/internal/manifest"
	"github.com/nema-im/tacet/internal/profile"
)

const profileUsage = `usage:
  tacet profile show [NAME]     the profiles and the projects that use them
  tacet profile sync [--all]    write the profile into this project (--all: into every project)
  tacet profile check [--all]   exit 1 if the written file is missing or out of date

A profile holds facts that are not secret, such as a company's name and
address. A project picks one in tacet.yml:

  profile:
    use: acme
    write: app/profile.json     # generated, commit it

Profiles are read from $TACET_PROFILES, else ~/.config/tacet/profiles.yml or
profiles.json. --all looks for tacet.yml below the directory set with
` + "`tacet config set projects DIR`" + ` ($TACET_PROJECTS).
`

// cmdProfile never loads bindings or opens a backend: profiles are public.
func (a *app) cmdProfile(args []string) error {
	if len(args) == 0 {
		return errors.New(profileUsage)
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "show":
		return a.profileShow(rest)
	case "sync", "check":
		return a.profileApply(sub, rest)
	case "help", "-h", "--help":
		fmt.Fprint(a.stdout, profileUsage)
		return nil
	}
	return fmt.Errorf("unknown `tacet profile %s`\n\n%s", sub, profileUsage)
}

func loadProfiles() (*profile.File, error) {
	home, err := config.Home()
	if err != nil {
		return nil, err
	}
	path := profile.Find(home)
	if path == "" {
		return nil, fmt.Errorf("no profiles file: create %s or set TACET_PROFILES (see `tacet profile help`)", filepath.Join(home, profile.FileNames[0]))
	}
	return profile.Load(path)
}

// profileProjects returns the manifests below the projects directory that
// use a profile. broken counts manifests that could not be read; each is
// reported, since it might use a profile too.
func (a *app) profileProjects(root string) (ms []*manifest.Manifest, broken int, err error) {
	paths, err := profile.FindFiles(root, manifest.FileName, a.stderr)
	if err != nil {
		return nil, 0, err
	}
	for _, p := range paths {
		m, err := manifest.Load(p)
		if err != nil {
			fmt.Fprintln(a.stderr, "tacet:", err)
			broken++
			continue
		}
		if m.Profile != nil {
			ms = append(ms, m)
		}
	}
	return ms, broken, nil
}

func (a *app) profileShow(args []string) error {
	fs, _ := a.flags("profile show")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 {
		return errors.New("usage: tacet profile show [NAME]")
	}
	f, err := loadProfiles()
	if err != nil {
		return err
	}
	names := f.Names()
	if len(pos) == 1 {
		if _, err := f.Get(pos[0]); err != nil {
			return err
		}
		names = pos
	}
	root := config.Projects()
	var projects []*manifest.Manifest
	if root != "" {
		if projects, _, err = a.profileProjects(root); err != nil {
			return err
		}
	}
	fmt.Fprintln(a.stdout, f.Path)
	for _, name := range names {
		fmt.Fprintf(a.stdout, "\n%s\n", name)
		p := f.Profiles[name]
		keys := make([]string, 0, len(p))
		for k := range p {
			if k != profile.Former {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
		for _, k := range keys {
			fmt.Fprintf(tw, "  %s\t%s\n", k, showValue(p[k]))
		}
		tw.Flush()
		if root == "" {
			continue
		}
		fmt.Fprintln(a.stdout, "  used by")
		used := 0
		for _, m := range projects {
			if m.Profile.Use == name {
				fmt.Fprintf(a.stdout, "    %s  %s\n", m.Project, m.ProfilePath())
				used++
			}
		}
		if used == 0 {
			fmt.Fprintf(a.stdout, "    no project below %s\n", root)
		}
	}
	if root == "" {
		fmt.Fprintln(a.stderr, "\nto list the projects that use a profile: tacet config set projects DIR")
	}
	return nil
}

// showValue prints a string as it is and anything nested as compact JSON.
func showValue(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Sprint(v)
	}
	return strings.TrimSpace(b.String())
}

// profileApply runs sync or check on this project, or with --all on every
// project. One broken project does not keep the others from being handled.
func (a *app) profileApply(cmd string, args []string) error {
	fs, c := a.flags("profile " + cmd)
	all := fs.Bool("all", false, "every project below the projects directory")
	if pos, err := parse(fs, args); err != nil {
		return err
	} else if len(pos) > 0 || (*all && c.manifest != "") {
		return fmt.Errorf("usage: tacet profile %s [--all | -f PATH]", cmd)
	}
	f, err := loadProfiles()
	if err != nil {
		return err
	}
	var projects []*manifest.Manifest
	problems := 0
	if *all {
		root := config.Projects()
		if root == "" {
			return errors.New("--all needs the directory with your projects: tacet config set projects DIR")
		}
		if projects, problems, err = a.profileProjects(root); err != nil {
			return err
		}
		if len(projects) == 0 {
			fmt.Fprintf(a.stdout, "no project below %s uses a profile\n", root)
		}
	} else {
		path := c.manifest
		if path == "" {
			wd, err := os.Getwd()
			if err != nil {
				return err
			}
			if path, err = manifest.Find(wd); err != nil {
				return err
			}
		}
		m, err := manifest.Load(path)
		if err != nil {
			return err
		}
		if m.Profile == nil {
			return fmt.Errorf("%s has no profile (see `tacet profile help`)", path)
		}
		projects = []*manifest.Manifest{m}
	}
	for _, m := range projects {
		if !a.profileOne(cmd, f, m) {
			problems++
		}
	}
	if problems > 0 {
		return exitError{1}
	}
	return nil
}

func (a *app) profileOne(cmd string, f *profile.File, m *manifest.Manifest) bool {
	line := func(mark, status string) {
		fmt.Fprintf(a.stdout, "  %s  %s  %s (%s): %s\n", mark, m.Project, m.Profile.Write, m.Profile.Use, status)
	}
	p, err := f.Get(m.Profile.Use)
	if err != nil {
		line("✗", err.Error())
		return false
	}
	if cmd == "sync" {
		wrote, err := p.Sync(m.ProfilePath())
		switch {
		case err != nil:
			line("✗", err.Error())
			return false
		case wrote:
			line("✓", "written, commit it")
		default:
			line("✓", "up to date")
		}
		return true
	}
	st, err := p.Check(m.ProfilePath())
	switch {
	case err != nil:
		line("✗", err.Error())
	case st == profile.Missing:
		line("✗", "missing, run `tacet profile sync`")
	case st == profile.Outdated:
		line("✗", "out of date, run `tacet profile sync`")
	default:
		line("✓", "up to date")
		return true
	}
	return false
}
