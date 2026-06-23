// Package config loads the obsidian extension's configuration: the vault root
// directories to scan, any explicit out-of-root vault paths, and the optional
// default vault id. It is SDK-independent — it reads through an
// extutil.FileStore (the SDK's DataFS in production, a DirFS in tests) — so the
// pure vault core and its tests never need to start the extension.
//
// See IMPLEMENTATION-PLAN.md §3 for the schema and behavior. The config file
// lives at $TERVA_HOME/ext-data/obsidian/config.json (the extension's writable
// data dir); the TERVA_OBSIDIAN_ROOTS env var (':'-separated) overrides `roots`
// for quick setup.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"terva-ext-obsidian/internal/extutil"
)

// FileName is the config file's name within the extension data dir.
const FileName = "config.json"

// Host-config field keys — these match the `config` field keys declared in
// extension.json, so terva's /extensions dialog and ApplyHost agree on names.
// List-valued fields arrive as ':'-separated strings (the dialog has no array
// type); ApplyHost splits them.
const (
	KeyRoots          = "roots"
	KeyDefaultVaultID = "defaultVaultId"
	KeyExcludeVaults  = "excludeVaults"
	KeyExplicitVaults = "explicitVaults"
)

// EnvRoots is the env var that overrides the configured roots (':'-separated).
const EnvRoots = "TERVA_OBSIDIAN_ROOTS"

// EnvExclude is the env var that ADDS hard-hide vault globs (':'-separated),
// appended to ExcludeVaults. It can only restrict (hide more), never loosen, so a
// restrictive-model launcher can hide sensitive vaults per-invocation.
const EnvExclude = "TERVA_OBSIDIAN_EXCLUDE"

// Config is the obsidian extension's on-disk configuration.
type Config struct {
	// Roots are parent directories scanned for vaults: each immediate
	// subdirectory containing a `.obsidian/` folder is a vault.
	Roots []string `json:"roots"`
	// Vaults are explicit vault root paths outside any scanned root.
	Vaults []string `json:"vaults"`
	// DefaultVaultID is an optional convenience default used when a tool call
	// omits `vaultId` (see IMPLEMENTATION-PLAN.md §5).
	DefaultVaultID string `json:"defaultVaultId"`
	// ExcludeVaults are glob patterns (matched against the vault id) for vaults
	// hidden ENTIRELY: not discovered, not listed, not readable by any tool. Use
	// for content a given model/machine must never see (e.g. "r18*").
	ExcludeVaults []string `json:"excludeVaults"`
	// ExplicitVaults are glob patterns for vaults that stay accessible by exact
	// vaultId but are EXCLUDED from the cross-vault *_all_vaults tools and never
	// used as an implicit default — the agent must name them deliberately.
	ExplicitVaults []string `json:"explicitVaults"`
}

// defaultConfig is written to config.json on first run when none exists. Keep it
// empty of real machine paths — those are private and must not be committed (see
// release.just's leak check). Users fill in `roots` or set TERVA_OBSIDIAN_ROOTS.
func defaultConfig() Config {
	return Config{Roots: []string{}, Vaults: []string{}, ExcludeVaults: []string{}, ExplicitVaults: []string{}}
}

// Load reads config.json through fs, creating a default file on first run if
// absent. It returns the FILE layer only — callers overlay host config
// (ApplyHost) and env (ApplyEnv) on top, in that order (env > host > file). A
// malformed file is a hard error (so a typo is loud, not silently ignored).
//
// TODO(core): the plan (§3) asks for a *commented* example on first run. JSON
// has no comments, so consider shipping a `config.example.jsonc` in the install
// dir (read-only layer) alongside the empty config.json written here.
func Load(fs extutil.FileStore) (Config, error) {
	cfg := defaultConfig()

	b, err := fs.ReadFile(FileName)
	switch {
	case err == nil:
		if uerr := json.Unmarshal(b, &cfg); uerr != nil {
			return Config{}, fmt.Errorf("config: parse %s: %w", FileName, uerr)
		}
	case os.IsNotExist(err):
		// First run: persist the default so the user has a file to edit.
		if data, merr := json.MarshalIndent(cfg, "", "  "); merr == nil {
			_ = fs.WriteFile(FileName, append(data, '\n'), 0o644)
		}
	default:
		return Config{}, fmt.Errorf("config: read %s: %w", FileName, err)
	}
	return cfg, nil
}

// HostValues are the terva-managed config values (extension.json `config`,
// resolved by the host), as raw strings. List fields are ':'-separated.
type HostValues struct {
	Roots          string
	DefaultVaultID string
	ExcludeVaults  string
	ExplicitVaults string
}

// ApplyHost overlays host-supplied values onto cfg, REPLACING a field only when
// its host value is non-empty (an unset field leaves the file value intact). This
// is the interactive layer: values set via terva's /extensions dialog win over
// the on-disk config.json, and an empty dialog field falls back to the file.
func ApplyHost(cfg *Config, hv HostValues) {
	if r := splitList(hv.Roots); len(r) > 0 {
		cfg.Roots = r
	}
	if d := strings.TrimSpace(hv.DefaultVaultID); d != "" {
		cfg.DefaultVaultID = d
	}
	if e := splitList(hv.ExcludeVaults); len(e) > 0 {
		cfg.ExcludeVaults = e
	}
	if x := splitList(hv.ExplicitVaults); len(x) > 0 {
		cfg.ExplicitVaults = x
	}
}

// ApplyEnv applies the env overrides (the top layer): TERVA_OBSIDIAN_ROOTS
// REPLACES roots when non-empty, while TERVA_OBSIDIAN_EXCLUDE APPENDS hard-hide
// globs (restrict-only, never loosens). Given raw values so tests don't touch
// the process environment.
func ApplyEnv(cfg *Config, rootsEnv, excludeEnv string) {
	if roots := splitList(rootsEnv); len(roots) > 0 {
		cfg.Roots = roots
	}
	if ex := splitList(excludeEnv); len(ex) > 0 {
		cfg.ExcludeVaults = append(cfg.ExcludeVaults, ex...)
	}
}

// splitList parses a ':'-separated, trimmed, non-empty list.
func splitList(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	var out []string
	for _, p := range strings.Split(s, ":") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
