package cli

import (
	"errors"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/nema-im/tacet/internal/backend"
	"github.com/nema-im/tacet/internal/envfmt"
)

// cmdDiff compares what tacet resolves with existing .env files, so a
// project can be moved over without guessing whether 1Password (or the
// store) holds the same values. Only the verdict is printed, never a value.
// Later files win, like `.env` followed by `.env.local`.
func (a *app) cmdDiff(args []string) error {
	fs, c := a.flags("diff")
	files, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return errors.New("usage: tacet diff [--stage NAME] FILE...   e.g. tacet diff .env .env.local")
	}
	have := map[string]string{}
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			return err
		}
		vals, err := envfmt.ParseDotenv(fh)
		fh.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		for k, v := range vals {
			have[k] = v
		}
	}
	p, err := a.load(c)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.stdout, "%s (stage %s) against %v\n", p.m.Project, p.stage, files)
	tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	differ := 0
	for _, key := range p.m.KeysFor(p.stage) {
		old, inFile := have[key]
		raw, linked := p.b.Get(p.m.Project, p.stage, key)
		if !linked {
			fmt.Fprintf(tw, "  -\t%s\tnot linked\n", key)
			continue
		}
		got, err := a.get(raw)
		switch {
		case errors.Is(err, backend.ErrNotFound) && (!inFile || old == ""):
			fmt.Fprintf(tw, "  =\t%s\tmissing in both\n", key)
		case errors.Is(err, backend.ErrNotFound):
			fmt.Fprintf(tw, "  ✗\t%s\tonly in the files (%s has no value)\n", key, raw)
			differ++
		case err != nil:
			return fmt.Errorf("%s: %w", key, err)
		case !inFile || old == "":
			fmt.Fprintf(tw, "  +\t%s\tonly in tacet (%s)\n", key, raw)
		case old == got:
			fmt.Fprintf(tw, "  =\t%s\tsame\n", key)
		default:
			fmt.Fprintf(tw, "  ✗\t%s\tdiffers from %s\n", key, raw)
			differ++
		}
	}
	tw.Flush()
	if differ > 0 {
		fmt.Fprintf(a.stdout, "%d secret(s) differ\n", differ)
		return exitError{1}
	}
	fmt.Fprintln(a.stdout, "nothing in the files is lost by switching to tacet")
	return nil
}

// get reads one reference.
func (a *app) get(raw string) (string, error) {
	ref, err := a.parseRef(raw)
	if err != nil {
		return "", err
	}
	be, err := a.reg.For(ref)
	if err != nil {
		return "", err
	}
	v, err := be.Get(a.ctx, ref)
	return string(v), err
}
