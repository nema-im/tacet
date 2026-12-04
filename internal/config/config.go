// Package config resolves where tacet keeps its local files. Every path can
// be overridden by an environment variable, so servers and CI jobs can point
// tacet at files they manage themselves.
package config

import (
	"errors"
	"os"
	"path/filepath"
)

// DefaultStage is used when neither --stage, TACET_STAGE nor `tacet config set stage` is set.
const DefaultStage = "dev"

// Home is the directory for tacet's own files: $TACET_HOME, else
// $XDG_CONFIG_HOME/tacet, else ~/.config/tacet.
func Home() (string, error) {
	if v := os.Getenv("TACET_HOME"); v != "" {
		return v, nil
	}
	if v := os.Getenv("XDG_CONFIG_HOME"); v != "" {
		return filepath.Join(v, "tacet"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.New("cannot find the home directory; set TACET_HOME")
	}
	return filepath.Join(home, ".config", "tacet"), nil
}

func pathFromEnv(env, name string) (string, error) {
	if v := os.Getenv(env); v != "" {
		return v, nil
	}
	h, err := Home()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, name), nil
}

// BindingsPath is the file that maps secrets to backend references
// ($TACET_BINDINGS, else <home>/bindings.yml).
func BindingsPath() (string, error) { return pathFromEnv("TACET_BINDINGS", "bindings.yml") }

// StorePath is the directory of the local encrypted store
// ($TACET_STORE, else <home>/store).
func StorePath() (string, error) { return pathFromEnv("TACET_STORE", "store") }

// IdentityPath is the age identity used to decrypt the local store
// ($TACET_IDENTITY, else <home>/identity.txt).
func IdentityPath() (string, error) { return pathFromEnv("TACET_IDENTITY", "identity.txt") }

// Stage picks the stage: the flag value, else $TACET_STAGE, else
// `tacet config set stage`, else "dev".
func Stage(flag string) string {
	if flag != "" {
		return flag
	}
	if v := setting("stage"); v != "" {
		return v
	}
	return DefaultStage
}
