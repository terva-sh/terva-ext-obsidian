package vault

import (
	"testing"

	"terva-ext-obsidian/internal/config"
)

// makeExcludeRoot builds a root with the four R18-style vaults plus Personal.
func makeExcludeRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, name := range []string{"Personal", "R18", "R18 - Misc", "Star Citizen"} {
		mkVault(t, root, name)
	}
	return root
}

func idsOf(set *VaultSet) map[string]*Vault {
	m := map[string]*Vault{}
	for _, v := range set.List() {
		m[v.ID] = v
	}
	return m
}

func TestExcludeVaultsHidesEntirely(t *testing.T) {
	root := makeExcludeRoot(t)
	set, err := Discover(config.Config{Roots: []string{root}, ExcludeVaults: []string{"r18*"}})
	if err != nil {
		t.Fatal(err)
	}
	got := idsOf(set)
	if _, ok := got["r18"]; ok {
		t.Error("r18 should be hidden by excludeVaults")
	}
	if _, ok := got["r18_misc"]; ok {
		t.Error("r18_misc should be hidden by excludeVaults")
	}
	if _, ok := got["personal"]; !ok {
		t.Error("personal should remain")
	}
	// Hidden vaults are unresolvable.
	if _, err := set.Resolve("r18"); err == nil {
		t.Error("Resolve(r18) should fail when hidden")
	}
}

func TestExplicitVaultsAccessibleButNotAggregated(t *testing.T) {
	root := makeExcludeRoot(t)
	set, err := Discover(config.Config{Roots: []string{root}, ExplicitVaults: []string{"r18*"}})
	if err != nil {
		t.Fatal(err)
	}
	got := idsOf(set)
	if v, ok := got["r18"]; !ok || !v.ExplicitOnly {
		t.Errorf("r18 should be present and ExplicitOnly; got %+v", v)
	}
	// Still resolvable by exact id.
	if _, err := set.Resolve("r18"); err != nil {
		t.Errorf("Resolve(r18) should succeed for explicit-only vault: %v", err)
	}
	// Excluded from the aggregate default selection.
	for _, v := range set.AggregateVaults() {
		if v.ExplicitOnly {
			t.Errorf("AggregateVaults included explicit-only vault %q", v.ID)
		}
	}
	// But honored when named explicitly in Select.
	sel, err := set.Select([]string{"r18"})
	if err != nil || len(sel) != 1 || sel[0].ID != "r18" {
		t.Errorf("Select([r18]) = %+v, err=%v; want the r18 vault", sel, err)
	}
	// Empty Select == AggregateVaults (no explicit-only).
	if def, _ := set.Select(nil); len(def) != len(set.AggregateVaults()) {
		t.Errorf("Select(nil) should equal AggregateVaults()")
	}
}

func TestEnvExcludeAppends(t *testing.T) {
	root := makeExcludeRoot(t)
	cfg := config.Config{Roots: []string{root}}
	// Simulate the env override appending a hard-hide glob.
	cfg.ExcludeVaults = append(cfg.ExcludeVaults, "star_citizen")
	set, _ := Discover(cfg)
	if _, ok := idsOf(set)["star_citizen"]; ok {
		t.Error("star_citizen should be hidden")
	}
}
