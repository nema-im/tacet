package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/nema-im/tacet/internal/ci"
	"github.com/nema-im/tacet/internal/config"
	"github.com/nema-im/tacet/internal/conventions"
	"github.com/nema-im/tacet/internal/manifest"
)

const ciUsage = `usage:
  tacet ci ls  [--group PATH | --project PATH]
  tacet ci set NAME [--group PATH | --project PATH] [--from REF | --stdin] [--no-mask] [--no-protect] [--env SCOPE]
  tacet ci rm  NAME [--group PATH | --project PATH] [--env SCOPE]

Writes CI/CD variables in GitLab. The value of NAME comes from --from REF,
else from NAME's binding in this project and stage (tacet.bindings.yml);
values are never printed. Without --group or --project the project is the
one named in tacet.yml. GitLab's URL and token: $TACET_GITLAB_URL and
$TACET_GITLAB_TOKEN, else "ci: gitlab:" in the conventions file (the token
there is a reference, e.g. op://Infra/GitLab Token ({group})/token).
`

func (a *app) cmdCI(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(a.stdout, ciUsage)
		return nil
	}
	sub, rest := args[0], args[1:]
	fs, c := a.flags("ci " + sub)
	group := fs.String("group", "", "GitLab group path, e.g. nema")
	projectPath := fs.String("project", "", "GitLab project path (default: the project in tacet.yml)")
	from := fs.String("from", "", "reference to read the value from")
	stdin := fs.Bool("stdin", false, "read the value from stdin (hidden on a terminal)")
	noMask := fs.Bool("no-mask", false, "do not mask the variable in job logs")
	noProtect := fs.Bool("no-protect", false, "also expose the variable to unprotected branches")
	env := fs.String("env", "", "environment scope (default: *)")
	convPath := fs.String("conventions", "", "conventions file")
	pos, err := parse(fs, rest)
	if err != nil {
		return err
	}

	target := ci.Target{Group: *group, Project: *projectPath}
	var p *project
	if target.Group == "" && target.Project == "" || sub == "set" && *from == "" && !*stdin {
		if p, err = a.load(c); err != nil {
			return fmt.Errorf("%w (or give --group/--project and --from)", err)
		}
		if target.Group == "" && target.Project == "" {
			target.Project = p.m.Project
		}
	}
	gl, err := a.gitlab(*convPath, target.TopGroup())
	if err != nil {
		return err
	}

	switch sub {
	case "ls", "list":
		if len(pos) != 0 {
			return errors.New(ciUsage)
		}
		vs, err := gl.List(a.ctx, target)
		if err != nil {
			return err
		}
		fmt.Fprintf(a.stdout, "%s (%d variables)\n", target, len(vs))
		tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
		for _, v := range vs {
			var flags []string
			for _, f := range []struct {
				on   bool
				name string
			}{{v.Protected, "protected"}, {v.Masked, "masked"}, {v.Hidden, "hidden"}} {
				if f.on {
					flags = append(flags, f.name)
				}
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\n", v.Key, v.Environment, strings.Join(flags, ", "))
		}
		return tw.Flush()

	case "set":
		if len(pos) != 1 {
			return errors.New(ciUsage)
		}
		name := pos[0]
		if !manifest.ValidKey(name) {
			return fmt.Errorf("invalid variable name %q", name)
		}
		var value string
		var source string
		switch {
		case *stdin:
			v, err := a.readValue(name)
			if err != nil {
				return err
			}
			value, source = string(v), "stdin"
		default:
			raw := *from
			if raw == "" {
				var ok bool
				if raw, ok = p.b.Get(p.m.Project, p.stage, name); !ok {
					return fmt.Errorf("%s is not linked in %s, %s: give --from REF", name, p.m.Project, p.stage)
				}
			}
			v, err := a.get(raw)
			if err != nil {
				return fmt.Errorf("%s: %w", raw, err)
			}
			value, source = v, raw
		}
		opts := ci.Options{Protected: !*noProtect, Masked: !*noMask, Raw: true, Environment: *env}
		if opts.Masked {
			if why := ci.Maskable(value); why != "" {
				return fmt.Errorf("GitLab cannot mask this value (%s); use --no-mask if it may show in job logs", why)
			}
		}
		created, err := gl.Set(a.ctx, target, name, value, opts)
		if err != nil {
			return err
		}
		verb := "updated"
		if created {
			verb = "created"
		}
		var flags []string
		if opts.Masked {
			flags = append(flags, "masked")
			if created {
				flags = append(flags, "hidden")
			}
		}
		if opts.Protected {
			flags = append(flags, "protected")
		}
		fmt.Fprintf(a.stdout, "%s %s in %s from %s (%s)\n", verb, name, target, source, strings.Join(flags, ", "))
		return nil

	case "rm", "remove", "delete":
		if len(pos) != 1 {
			return errors.New(ciUsage)
		}
		if err := gl.Delete(a.ctx, target, pos[0], *env); err != nil {
			return err
		}
		fmt.Fprintf(a.stdout, "removed %s from %s\n", pos[0], target)
		return nil
	}
	return fmt.Errorf("unknown `tacet ci %s`\n\n%s", sub, ciUsage)
}

// gitlab builds the GitLab client from the environment or the conventions.
func (a *app) gitlab(convPath, group string) (*ci.GitLab, error) {
	g := &ci.GitLab{BaseURL: os.Getenv("TACET_GITLAB_URL"), Token: strings.TrimSpace(os.Getenv("TACET_GITLAB_TOKEN"))}
	if g.BaseURL == "" || g.Token == "" {
		home, err := config.Home()
		if err != nil {
			return nil, err
		}
		if path := conventions.Find(convPath, home); path != "" {
			conv, err := conventions.Load(path)
			if err != nil {
				return nil, err
			}
			if g.BaseURL == "" {
				g.BaseURL = conv.CI.GitLab.URL
			}
			if g.Token == "" && conv.CI.GitLab.Token != "" {
				ref := conv.CI.GitLab.TokenRef(group)
				v, err := a.get(ref)
				if err != nil {
					return nil, fmt.Errorf("GitLab token %s: %w", ref, err)
				}
				g.Token = strings.TrimSpace(v)
			}
		}
	}
	if g.BaseURL == "" {
		g.BaseURL = "https://gitlab.com"
	}
	if g.Token == "" {
		return nil, errors.New("no GitLab token: set TACET_GITLAB_TOKEN, or ci.gitlab.token in the conventions file")
	}
	return g, nil
}
