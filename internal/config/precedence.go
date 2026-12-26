package config

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

const repoConfigFileName = ".appstorys-cli.yaml"

// LoadOptions controls how Load resolves a Config.
type LoadOptions struct {
	// Root is the project root to look for .appstorys-cli.yaml in.
	Root string
	// ExplicitPath, if set (the --config flag), is used instead of
	// Root/.appstorys-cli.yaml. It is an error for an explicit path not
	// to exist; an implicit one is simply skipped.
	ExplicitPath string
	// Env is consulted for APPSTORYS_CLI_* overrides. Callers normally
	// pass a map built from os.Environ(); tests can pass a fixed map.
	Env map[string]string
	// FlagOverrides, if set, is applied last, after env, so CLI flags
	// always win.
	FlagOverrides func(*Config)
}

// Load resolves a Config following flags -> env -> repo config ->
// defaults precedence (each stage overrides the previous where it sets a
// value).
func Load(opts LoadOptions) (*Config, error) {
	cfg := Default()

	path := opts.ExplicitPath
	required := path != ""
	if path == "" {
		path = filepath.Join(opts.Root, repoConfigFileName)
	}

	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		// Strict: a misspelled key in an editable spec must be an error, not
		// a setting that silently does nothing.
		var repoCfg Config
		dec := yaml.NewDecoder(bytes.NewReader(data))
		dec.KnownFields(true)
		if err := dec.Decode(&repoCfg); err != nil && err != io.EOF {
			return nil, &ConfigError{Path: path, Err: err}
		}
		for i, w := range repoCfg.Wrappers {
			if err := w.check(); err != nil {
				return nil, &ConfigError{Path: path, Err: fmt.Errorf("wrappers, entry %d: %w", i+1, err)}
			}
		}
		mergeConfig(&cfg, repoCfg)
	case os.IsNotExist(err) && !required:
		// No repo config, and none was explicitly requested: defaults
		// stand.
	default:
		return nil, &ConfigError{Path: path, Err: err}
	}

	applyEnv(&cfg, opts.Env)

	if opts.FlagOverrides != nil {
		opts.FlagOverrides(&cfg)
	}

	return &cfg, nil
}

// mergeConfig overrides base with every field repoCfg explicitly set.
func mergeConfig(base *Config, repoCfg Config) {
	if repoCfg.Version != 0 {
		base.Version = repoCfg.Version
	}
	if repoCfg.Platforms != nil {
		base.Platforms = repoCfg.Platforms
	}
	if repoCfg.Include != nil {
		base.Include = repoCfg.Include
	}
	if repoCfg.Exclude != nil {
		base.Exclude = repoCfg.Exclude
	}
	if repoCfg.Receivers != nil {
		base.Receivers = repoCfg.Receivers
	}
	if repoCfg.Wrappers != nil {
		base.Wrappers = repoCfg.Wrappers
	}
	if repoCfg.Naming.Events != "" {
		base.Naming.Events = repoCfg.Naming.Events
	}
	if repoCfg.Rules != nil {
		base.Rules = repoCfg.Rules
	}
	if repoCfg.Screens.Ignore != nil {
		base.Screens.Ignore = repoCfg.Screens.Ignore
	}
	if repoCfg.Screens.Extra != nil {
		base.Screens.Extra = repoCfg.Screens.Extra
	}
	if repoCfg.Screens.Names != nil {
		base.Screens.Names = repoCfg.Screens.Names
	}
	if repoCfg.Screens.RouteHelpers != nil {
		base.Screens.RouteHelpers = repoCfg.Screens.RouteHelpers
	}
	if repoCfg.Screens.RouteTables != nil {
		base.Screens.RouteTables = repoCfg.Screens.RouteTables
	}
	if repoCfg.Screens.Trackers != nil {
		base.Screens.Trackers = repoCfg.Screens.Trackers
	}
	if repoCfg.Events.Classes != nil {
		base.Events.Classes = repoCfg.Events.Classes
	}
	for _, f := range []struct {
		dst *string
		src string
	}{
		{&base.Init.TokenExpr, repoCfg.Init.TokenExpr},
		{&base.Init.AppIDExpr, repoCfg.Init.AppIDExpr},
		{&base.Init.AccountIDExpr, repoCfg.Init.AccountIDExpr},
		{&base.Init.UserIDExpr, repoCfg.Init.UserIDExpr},
		{&base.Init.Entry, repoCfg.Init.Entry},
		{&base.Init.After, repoCfg.Init.After},
	} {
		if f.src != "" {
			*f.dst = f.src
		}
	}
	base.Init.KeyConfirmed = base.Init.KeyConfirmed || repoCfg.Init.KeyConfirmed
	if repoCfg.Integrate.MinConfidence != 0 {
		base.Integrate.MinConfidence = repoCfg.Integrate.MinConfidence
	}
	if repoCfg.Integrate.Flows != nil {
		base.Integrate.Flows = repoCfg.Integrate.Flows
	}
	if repoCfg.API.URL != "" {
		base.API.URL = repoCfg.API.URL
	}
	if repoCfg.API.AuthURL != "" {
		base.API.AuthURL = repoCfg.API.AuthURL
	}
	if repoCfg.API.ClientID != "" {
		base.API.ClientID = repoCfg.API.ClientID
	}
	base.Link = repoCfg.Link
	base.Sweep = repoCfg.Sweep
}

// applyEnv overrides the small set of fields that matter this phase from
// APPSTORYS_CLI_* environment variables. Expand this list as later
// phases add config fields that need env overrides.
func applyEnv(cfg *Config, env map[string]string) {
	if v, ok := env["APPSTORYS_CLI_PLATFORMS"]; ok && v != "" {
		cfg.Platforms = strings.Split(v, ",")
	}
	if v, ok := env["APPSTORYS_CLI_INCLUDE"]; ok && v != "" {
		cfg.Include = strings.Split(v, ",")
	}
	if v, ok := env["APPSTORYS_CLI_EXCLUDE"]; ok && v != "" {
		cfg.Exclude = strings.Split(v, ",")
	}
	if v := env["APPSTORYS_CLI_API_URL"]; v != "" {
		cfg.API.URL = v
	}
	if v := env["APPSTORYS_CLI_AUTH_URL"]; v != "" {
		cfg.API.AuthURL = v
	}
	if v := env["APPSTORYS_CLI_CLIENT_ID"]; v != "" {
		cfg.API.ClientID = v
	}
}
