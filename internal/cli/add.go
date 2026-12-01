package cli

import (
	"bufio"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/term"

	"github.com/nema-im/tacet/internal/backend"
	"github.com/nema-im/tacet/internal/config"
	"github.com/nema-im/tacet/internal/conventions"
	"github.com/nema-im/tacet/internal/manifest"
)

// cmdAdd creates a new secret in 1Password following the team's
// conventions, adds it to the manifest if needed and links it.
func (a *app) cmdAdd(args []string) error {
	fs, c := a.flags("add")
	convPath := fs.String("conventions", "", "conventions file (default: $TACET_CONVENTIONS, else ~/.config/tacet/conventions.yml)")
	purpose := fs.String("purpose", "", "purpose from the conventions (default: the one matching the stage)")
	service := fs.String("service", "", "service name, e.g. Slack (default: from KEY)")
	kind := fs.String("kind", "", "what it is, e.g. Bot Token (default: from KEY)")
	field := fs.String("field", "", "field name (default: from KEY)")
	vault := fs.String("vault", "", "vault (default: from the conventions)")
	item := fs.String("item", "", "item title or ID to add the field to, or the title of a new item")
	url := fs.String("url", "", "website of the service (1Password shows its logo)")
	optional := fs.Bool("optional", false, "mark the secret optional when adding it to the manifest")
	yes := fs.Bool("yes", false, "do not ask, take the proposal (needed without a terminal)")
	dry := fs.Bool("dry-run", false, "show what would be created, change nothing")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: tacet add KEY [--stage NAME] [--purpose NAME] [--service NAME] [--kind TEXT] [--field NAME] [--item TITLE] [--url URL] [--dry-run] [--yes]")
	}
	key := pos[0]
	if !manifest.ValidKey(key) {
		return fmt.Errorf("invalid secret name %q", key)
	}
	p, err := a.load(c)
	if err != nil {
		return err
	}
	if raw, ok := p.b.Get(p.m.Project, p.stage, key); ok {
		return fmt.Errorf("%s is already linked to %s in %s (to change the value: tacet set %s --stage %s)", key, raw, p.stage, key, p.stage)
	}

	home, err := config.Home()
	if err != nil {
		return err
	}
	var prop conventions.Proposal
	if path := conventions.Find(*convPath, home); path != "" {
		conv, err := conventions.Load(path)
		if err != nil {
			return err
		}
		prop, err = conv.Propose(conventions.Input{Key: key, Project: p.m.Project, Stage: p.stage, Purpose: *purpose, Service: *service, Kind: *kind, Field: *field})
		if err != nil {
			return err
		}
	} else {
		if *vault == "" || *item == "" {
			return errors.New("no conventions file: give --vault and --item (or create ~/.config/tacet/conventions.yml, see the README)")
		}
		prop = conventions.Proposal{Field: strings.ToLower(key), Tags: []string{"tacet"}}
		if *field != "" {
			prop.Field = *field
		}
	}
	if *vault != "" {
		prop.Vault = *vault
	}
	if *item != "" {
		prop.Title = *item
	}
	if *url != "" {
		prop.URL = *url
	}

	be, err := a.reg.ForScheme("op")
	if err != nil {
		return err
	}
	interactive := term.IsTerminal(int(a.stdin.Fd())) && !*yes
	in := bufio.NewReader(a.stdin)
	ask := func(q, def string) (string, error) {
		fmt.Fprintf(a.stderr, "%s [%s]: ", q, def)
		line, err := in.ReadString('\n')
		if err != nil {
			return "", err
		}
		if line = strings.TrimSpace(line); line != "" {
			return line, nil
		}
		return def, nil
	}

	// Reuse an item that already exists: the exact title, or one of the
	// project's items for the same service (e.g. the Slack OAuth App when
	// adding a Slack signing secret).
	existing := false
	if lister, ok := be.(backend.Lister); ok && prop.Vault != "" {
		titles, err := lister.List(a.ctx, prop.Vault)
		if err != nil {
			return err
		}
		var related []string
		group := strings.ToLower(conventions.ProjectPrefix(p.m.Project) + " - " + prop.Service + " ")
		for _, t := range titles {
			t = strings.TrimSuffix(t, "/")
			switch {
			case strings.EqualFold(t, prop.Title):
				existing = true
			case prop.Service != "" && strings.HasPrefix(strings.ToLower(t), group):
				related = append(related, t)
			}
		}
		if !existing && *item == "" && len(related) > 0 {
			if interactive {
				fmt.Fprintf(a.stderr, "%s already has items for %s:\n", prop.Vault, prop.Service)
				fmt.Fprintf(a.stderr, "  0) new item: %s\n", prop.Title)
				for i, t := range related {
					fmt.Fprintf(a.stderr, "  %d) add field %q to: %s\n", i+1, prop.Field, t)
				}
				choice, err := ask("choose", "0")
				if err != nil {
					return err
				}
				var n int
				if _, err := fmt.Sscan(choice, &n); err != nil || n < 0 || n > len(related) {
					return fmt.Errorf("no choice %q", choice)
				}
				if n > 0 {
					prop.Title, existing = related[n-1], true
				}
			} else {
				fmt.Fprintf(a.stderr, "note: %s also has %s; use --item to add the field there\n", prop.Vault, strings.Join(related, ", "))
			}
		}
	}

	for {
		ref := fmt.Sprintf("op://%s/%s/%s", prop.Vault, prop.Title, prop.Field)
		what := "new item"
		if existing {
			what = "new field in existing item"
		}
		fmt.Fprintf(a.stdout, "%s (%s, stage %s)\n", key, p.m.Project, p.stage)
		fmt.Fprintf(a.stdout, "  vault    %s\n  item     %s  (%s)\n  field    %s", prop.Vault, prop.Title, what, prop.Field)
		if prop.Plain {
			fmt.Fprint(a.stdout, "  (visible)")
		}
		fmt.Fprintln(a.stdout)
		if !existing {
			fmt.Fprintf(a.stdout, "  website  %s\n  tags     %s\n", orDash(prop.URL), orDash(strings.Join(prop.Tags, ", ")))
		}
		fmt.Fprintf(a.stdout, "  ref      %s\n", ref)
		if *dry {
			return nil
		}
		if !interactive {
			if !*yes {
				return errors.New("no terminal to confirm on: check the proposal with --dry-run, then run again with --yes")
			}
			return a.addCommit(p, key, ref, be, prop, existing, *optional)
		}
		answer, err := ask("create? y = yes, e = edit, n = cancel", "y")
		if err != nil {
			return err
		}
		switch strings.ToLower(answer) {
		case "y", "yes", "j", "ja":
			return a.addCommit(p, key, ref, be, prop, existing, *optional)
		case "n", "no", "nein":
			return errors.New("cancelled, nothing created")
		case "e", "edit":
			for _, f := range []struct {
				q string
				v *string
			}{{"vault", &prop.Vault}, {"item", &prop.Title}, {"field", &prop.Field}, {"website", &prop.URL}} {
				if *f.v, err = ask(f.q, *f.v); err != nil {
					return err
				}
			}
			if strings.Contains(prop.Title, "/") || strings.Contains(prop.Vault, "/") || strings.Contains(prop.Field, "/") {
				return errors.New("vault, item and field cannot contain /")
			}
			existing = false
			if lister, ok := be.(backend.Lister); ok {
				titles, err := lister.List(a.ctx, prop.Vault)
				if err != nil {
					return err
				}
				for _, t := range titles {
					if strings.EqualFold(strings.TrimSuffix(t, "/"), prop.Title) {
						existing = true
					}
				}
			}
		default:
			fmt.Fprintln(a.stderr, "answer y, e or n")
		}
	}
}

// addCommit stores the value, adds the key to the manifest and links it.
func (a *app) addCommit(p *project, key, raw string, be backend.Backend, prop conventions.Proposal, existing, optional bool) error {
	ref, err := a.parseRef(raw)
	if err != nil {
		return err
	}
	if existing {
		has, err := be.Exists(a.ctx, ref)
		if err != nil {
			return err
		}
		if has {
			return fmt.Errorf("%s already has a value; link it with `tacet link %s %s` or change it with `tacet set`", ref, key, ref)
		}
	}
	v, err := a.readValue(key)
	if err != nil {
		return err
	}
	opts := backend.ItemOptions{Tags: prop.Tags, URL: prop.URL, Plain: prop.Plain,
		Notes: fmt.Sprintf("%s in %s (stage %s). Created by tacet add.", key, p.m.Project, p.stage)}
	if s, ok := be.(backend.ItemSetter); ok {
		err = s.SetItem(a.ctx, ref, v, opts)
	} else {
		err = be.Set(a.ctx, ref, v)
	}
	if err != nil {
		return err
	}
	if _, ok := p.m.Secrets[key]; !ok {
		if err := manifest.AddToFile(p.m.Path, key, manifest.Secret{Optional: optional, Stages: []string{p.stage}}); err != nil {
			return fmt.Errorf("stored in %s, but %w", ref, err)
		}
		fmt.Fprintf(a.stdout, "added %s to %s (stages: %s)\n", key, p.m.Path, p.stage)
	}
	p.b.Set(p.m.Project, p.stage, key, ref.String())
	if err := p.b.Save(); err != nil {
		return fmt.Errorf("stored in %s, but %w", ref, err)
	}
	fmt.Fprintf(a.stdout, "stored %s in %s, linked in %s\n", key, ref, p.b.Path())
	return nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
