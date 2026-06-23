package config

import (
	"os"
	"path/filepath"
	"testing"

	"terva-ext-obsidian/internal/extutil"
)

func TestLoadAndLayering(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, FileName),
		[]byte(`{"roots":["/file/root"],"defaultVaultId":"filedef","explicitVaults":["e1*"]}`), 0o644)
	fs := extutil.NewDirFS(dir)

	cfg, err := Load(fs)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Roots) != 1 || cfg.Roots[0] != "/file/root" || cfg.DefaultVaultID != "filedef" {
		t.Fatalf("file layer: roots=%v default=%q", cfg.Roots, cfg.DefaultVaultID)
	}

	// Host overlay: set fields REPLACE; empty fields keep the file value.
	ApplyHost(&cfg, HostValues{Roots: "/host/a:/host/b", ExplicitVaults: "h1*:h2*"})
	if len(cfg.Roots) != 2 || cfg.Roots[1] != "/host/b" {
		t.Errorf("host roots should replace: %v", cfg.Roots)
	}
	if cfg.DefaultVaultID != "filedef" {
		t.Errorf("empty host default should keep file value, got %q", cfg.DefaultVaultID)
	}
	if len(cfg.ExplicitVaults) != 2 || cfg.ExplicitVaults[0] != "h1*" {
		t.Errorf("host explicit should replace: %v", cfg.ExplicitVaults)
	}

	// Env overlay (top): roots REPLACE, excludes APPEND.
	cfg.ExcludeVaults = []string{"base"}
	ApplyEnv(&cfg, "/env/root", "r18*:secret")
	if len(cfg.Roots) != 1 || cfg.Roots[0] != "/env/root" {
		t.Errorf("env roots should replace host: %v", cfg.Roots)
	}
	if len(cfg.ExcludeVaults) != 3 { // base + r18* + secret
		t.Errorf("env excludes should append: %v", cfg.ExcludeVaults)
	}
}

func TestLoadFirstRunWritesDefault(t *testing.T) {
	dir := t.TempDir()
	if _, err := Load(extutil.NewDirFS(dir)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, FileName)); err != nil {
		t.Errorf("first-run default config not written: %v", err)
	}
}
