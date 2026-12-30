package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// SettingsFileName is the file `tacet config` writes in the tacet directory.
const SettingsFileName = "config.yml"

// Settings are a user's defaults, set with `tacet config set`. An
// environment variable always wins over the file, a flag over both.
type Settings struct {
	Stage     string `yaml:"stage,omitempty"`
	OPAccount string `yaml:"op_account,omitempty"`
	Projects  string `yaml:"projects,omitempty"`
}

// Setting describes one key of `tacet config`.
type Setting struct {
	Key   string   // as typed: stage, op-account, projects
	Env   []string // environment variables that win over the file
	Help  string
	field func(*Settings) *string
}

// Keys lists the settings `tacet config` knows, in display order.
var Keys = []Setting{
	{Key: "stage", Env: []string{"TACET_STAGE"}, Help: `stage when --stage is not given (default "` + DefaultStage + `")`,
		field: func(s *Settings) *string { return &s.Stage }},
	{Key: "op-account", Env: []string{"TACET_OP_ACCOUNT", "OP_ACCOUNT"}, Help: "1Password account for the desktop app sign-in (name, sign-in address or account ID)",
		field: func(s *Settings) *string { return &s.OPAccount }},
	{Key: "projects", Env: []string{"TACET_PROJECTS"}, Help: "directory with your projects, for tacet profile --all",
		field: func(s *Settings) *string { return &s.Projects }},
}

// Lookup returns the setting named key.
func Lookup(key string) (Setting, error) {
	for _, s := range Keys {
		if s.Key == key {
			return s, nil
		}
	}
	var names []string
	for _, s := range Keys {
		names = append(names, s.Key)
	}
	sort.Strings(names)
	return Setting{}, fmt.Errorf("unknown setting %q (have %s)", key, strings.Join(names, ", "))
}

// Get returns the value stored in s for this setting.
func (k Setting) Get(s *Settings) string { return *k.field(s) }

// Set stores v in s for this setting ("" removes it).
func (k Setting) Set(s *Settings, v string) { *k.field(s) = v }

// Effective returns the value in use and where it comes from: an
// environment variable, the settings file, or "" when unset.
func (k Setting) Effective(s *Settings) (value, source string) {
	for _, e := range k.Env {
		if v := os.Getenv(e); v != "" {
			return v, "$" + e
		}
	}
	if v := k.Get(s); v != "" {
		return v, "config"
	}
	return "", ""
}

// SettingsPath is <home>/config.yml.
func SettingsPath() (string, error) {
	h, err := Home()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, SettingsFileName), nil
}

// LoadSettings reads the settings file; a missing file is empty settings.
func LoadSettings() (*Settings, error) {
	path, err := SettingsPath()
	if err != nil {
		return nil, err
	}
	s := &Settings{}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(s); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// SaveSettings writes the settings file (mode 0600).
func SaveSettings(s *Settings) error {
	path, err := SettingsPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := yaml.Marshal(s)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(data)) == "{}" {
		data = nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append([]byte("# tacet config set KEY VALUE (see tacet config)\n"), data...), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// setting returns the effective value of key, ignoring a broken file (the
// command that reads it reports the error).
func setting(key string) string {
	k, err := Lookup(key)
	if err != nil {
		return ""
	}
	s, err := LoadSettings()
	if err != nil {
		s = &Settings{}
	}
	v, _ := k.Effective(s)
	return v
}

// OPAccount is the 1Password account for the desktop app sign-in:
// $TACET_OP_ACCOUNT, else $OP_ACCOUNT, else `tacet config set op-account`.
func OPAccount() string { return setting("op-account") }

// Projects is the directory `tacet profile` searches for projects:
// $TACET_PROJECTS, else `tacet config set projects`; "" when unset.
func Projects() string { return setting("projects") }
