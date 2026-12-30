package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/nema-im/tacet/internal/config"
)

const configUsage = `usage:
  tacet config                   show the settings in use and where each comes from
  tacet config get KEY           print one setting
  tacet config set KEY VALUE     save a setting in ~/.config/tacet/config.yml
  tacet config unset KEY         remove a saved setting

Settings:
  stage        stage when --stage is not given (default "dev")
  op-account   1Password account for the desktop app sign-in
  projects     directory with your projects, for tacet profile --all

An environment variable wins over the file (TACET_STAGE; TACET_OP_ACCOUNT,
OP_ACCOUNT; TACET_PROJECTS), a flag wins over both.
`

func (a *app) cmdConfig(args []string) error {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		fmt.Fprint(a.stdout, configUsage)
		return nil
	}
	s, err := config.LoadSettings()
	if err != nil {
		return err
	}
	if len(args) == 0 || args[0] == "ls" || args[0] == "list" {
		path, _ := config.SettingsPath()
		fmt.Fprintf(a.stdout, "%s\n", path)
		tw := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
		for _, k := range config.Keys {
			v, src := k.Effective(s)
			switch {
			case src == "":
				v, src = "-", "not set"
				if k.Key == "stage" {
					v, src = config.DefaultStage, "default"
				}
			case src != "config" && k.Get(s) != "":
				src += ", overrides config"
			}
			fmt.Fprintf(tw, "  %s\t%s\t(%s)\n", k.Key, v, src)
		}
		return tw.Flush()
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "get":
		if len(rest) != 1 {
			return errors.New(configUsage)
		}
		k, err := config.Lookup(rest[0])
		if err != nil {
			return err
		}
		v, _ := k.Effective(s)
		if v == "" && k.Key == "stage" {
			v = config.DefaultStage
		}
		if v == "" {
			return exitError{1}
		}
		fmt.Fprintln(a.stdout, v)
		return nil
	case "set":
		if len(rest) != 2 {
			return errors.New(configUsage)
		}
		k, err := config.Lookup(rest[0])
		if err != nil {
			return err
		}
		v := strings.TrimSpace(rest[1])
		if v == "" || strings.ContainsAny(v, "\n\r") {
			return fmt.Errorf("%s: give a value (use `tacet config unset %s` to remove it)", k.Key, k.Key)
		}
		if k.Key == "projects" {
			// a relative path would mean something else in the next directory
			if v, err = filepath.Abs(v); err != nil {
				return err
			}
			if fi, err := os.Stat(v); err != nil || !fi.IsDir() {
				return fmt.Errorf("projects: %s is not a directory", v)
			}
		}
		k.Set(s, v)
		if err := config.SaveSettings(s); err != nil {
			return err
		}
		fmt.Fprintf(a.stdout, "%s = %s\n", k.Key, v)
		if ev, src := k.Effective(s); src != "config" {
			fmt.Fprintf(a.stderr, "note: %s is set to %q and wins over this setting\n", strings.TrimPrefix(src, "$"), ev)
		}
		return nil
	case "unset", "rm":
		if len(rest) != 1 {
			return errors.New(configUsage)
		}
		k, err := config.Lookup(rest[0])
		if err != nil {
			return err
		}
		k.Set(s, "")
		if err := config.SaveSettings(s); err != nil {
			return err
		}
		fmt.Fprintf(a.stdout, "removed %s\n", k.Key)
		return nil
	}
	return fmt.Errorf("unknown `tacet config %s`\n\n%s", sub, configUsage)
}
