package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	configVersion = "1"
	defaultConfig = "metascan.json"
)

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

const configExample = `{
  "version": "1",
  "sources": [
    {
      "type": "postgres",
      "dsn_env": "DATABASE_URL",
      "schemas": ["public"],
      "snapshot": "schema/snapshot.json"
    }
  ]
}`

// config is the metascan.json file. Paths in it are relative to the file.
type config struct {
	Version string         `json:"version"`
	FailOn  string         `json:"fail_on"`
	Sources []sourceConfig `json:"sources"`

	dir string
}

type sourceConfig struct {
	// Name defaults to the type.
	Name     string `json:"name"`
	Type     string `json:"type"`
	Snapshot string `json:"snapshot"`
	Allow    string `json:"allow"`
	// AllowStale is for a source that others change, such as a shared cluster.
	AllowStale bool `json:"allow_stale_snapshot"`

	// DSN exists only to explain why it is refused.
	DSN     any      `json:"dsn"`
	DSNEnv  string   `json:"dsn_env"`
	Schemas []string `json:"schemas"`

	Brokers         []string `json:"brokers"`
	BrokersEnv      string   `json:"brokers_env"`
	TLS             bool     `json:"tls"`
	IncludeInternal bool     `json:"include_internal"`
	AllConfigs      bool     `json:"all_configs"`
}

func readConfig(path string) (config, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return config{}, withHint(err, "Create it, for example:\n\n"+configExample)
	}
	if err != nil {
		return config{}, err
	}
	defer f.Close()
	return parseConfig(f, path)
}

func parseConfig(r io.Reader, path string) (config, error) {
	// Unknown keys are errors, because a misspelt key would silently change
	// what is checked.
	var c config
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return config{}, fmt.Errorf("%s: %w", path, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return config{}, fmt.Errorf("%s: unexpected data after the JSON object", path)
	}
	for i := range c.Sources {
		if s := &c.Sources[i]; s.Name == "" {
			s.Name = s.Type
		}
	}
	if err := c.validate(); err != nil {
		return config{}, fmt.Errorf("%s: %w", path, err)
	}
	c.dir = filepath.Dir(path)
	return c, nil
}

func (c config) validate() error {
	var errs []error
	if c.Version != configVersion {
		errs = append(errs, fmt.Errorf("unsupported version %q (want %q)", c.Version, configVersion))
	}
	if c.FailOn != "" && !validFailOn(c.FailOn) {
		errs = append(errs, fmt.Errorf("fail_on must be breaking, risky, any or none, not %q", c.FailOn))
	}
	if len(c.Sources) == 0 {
		errs = append(errs, errors.New("sources is empty"))
	}
	names, snapshots, databases := map[string]bool{}, map[string]bool{}, 0
	for _, s := range c.Sources {
		if s.isDatabase() {
			databases++
		}
	}
	for i, s := range c.Sources {
		add := func(format string, args ...any) {
			errs = append(errs, fmt.Errorf("sources[%d]: "+format, append([]any{i}, args...)...))
		}
		switch {
		case s.isDatabase():
			if len(s.Brokers) > 0 || s.BrokersEnv != "" || s.TLS || s.IncludeInternal || s.AllConfigs {
				add("brokers, brokers_env, tls, include_internal and all_configs are only for kafka")
			}
			if databases > 1 && s.DSNEnv == "" {
				add("dsn_env is required when there is more than one database")
			}
		case s.Type == "kafka":
			if s.DSNEnv != "" || len(s.Schemas) > 0 {
				add("dsn_env and schemas are not for kafka")
			}
			if (len(s.Brokers) > 0) == (s.BrokersEnv != "") {
				add("kafka needs either brokers or brokers_env")
			}
		default:
			add("type must be postgres, mysql or kafka, not %q", s.Type)
		}
		if s.DSN != nil {
			add("dsn is not allowed, because this file is committed: put the connection string in an environment variable and name that variable in dsn_env")
		}
		// The value is not printed, because it may be a connection string.
		if s.DSNEnv != "" && !envName.MatchString(s.DSNEnv) {
			add("dsn_env must be the name of an environment variable, not a connection string")
		}
		if s.BrokersEnv != "" && !envName.MatchString(s.BrokersEnv) {
			add("brokers_env must be the name of an environment variable")
		}
		if names[s.Name] {
			add("name %q is used twice", s.Name)
		}
		names[s.Name] = true
		switch snapshot := filepath.Clean(s.Snapshot); {
		case s.Snapshot == "":
			add("snapshot is required")
		case snapshots[snapshot]:
			add("snapshot %q is used twice", s.Snapshot)
		default:
			snapshots[snapshot] = true
		}
	}
	return errors.Join(errs...)
}

func (s sourceConfig) isDatabase() bool { return s.Type == "postgres" || s.Type == "mysql" }

// path resolves a path from the file against the directory of the file.
func (c config) path(p string) string {
	p = filepath.FromSlash(p)
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(c.dir, p)
}

// counterpart finds the source of c that s was before: the one with the same
// name, or else the one with the same snapshot file.
func (c config) counterpart(s sourceConfig) (sourceConfig, bool) {
	for _, old := range c.Sources {
		if old.Name == s.Name {
			return old, true
		}
	}
	for _, old := range c.Sources {
		if filepath.Clean(old.Snapshot) == filepath.Clean(s.Snapshot) {
			return old, true
		}
	}
	return sourceConfig{}, false
}

// pick returns the named sources, or all of them.
func (c config) pick(names []string) ([]sourceConfig, error) {
	if len(names) == 0 {
		return c.Sources, nil
	}
	var picked []sourceConfig
	var known []string
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	for _, s := range c.Sources {
		known = append(known, s.Name)
		if want[s.Name] {
			picked = append(picked, s)
			delete(want, s.Name)
		}
	}
	for _, n := range names {
		if want[n] {
			return nil, fmt.Errorf("no source named %q (have %s)", n, strings.Join(known, ", "))
		}
	}
	return picked, nil
}

// connection turns the source into the settings of the extract command.
func (s sourceConfig) connection(getenv func(string) string) (extractConfig, error) {
	cfg := extractConfig{
		source: s.Type, schemas: s.Schemas, brokers: s.Brokers, tls: s.TLS,
		includeInternal: s.IncludeInternal, allConfigs: s.AllConfigs,
	}
	env := s.BrokersEnv
	if s.isDatabase() {
		if env = s.DSNEnv; env == "" {
			env = dsnEnv
		}
	}
	if env == "" {
		return cfg, nil
	}
	value := strings.TrimSpace(getenv(env))
	if value == "" {
		return cfg, fmt.Errorf("environment variable %s is not set", env)
	}
	if s.isDatabase() {
		cfg.dsn = value
		return cfg, nil
	}
	return cfg, (*listFlag)(&cfg.brokers).Set(value)
}
