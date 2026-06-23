package vault

import (
	"path/filepath"
	"testing"

	"terva-ext-obsidian/internal/config"
)

// aggregateSet builds a root with two normal vaults (alpha, beta) and one
// explicit-only vault (secret), each holding a note containing "needle".
func aggregateSet(t *testing.T) *VaultSet {
	t.Helper()
	root := t.TempDir()
	for _, name := range []string{"alpha", "beta", "secret"} {
		dir := mkVault(t, root, name)
		mustWrite(t, filepath.Join(dir, "n.md"), "---\ntags:\n  - "+name+"\n---\nneedle in "+name+"\n")
	}
	set, err := Discover(config.Config{Roots: []string{root}, ExplicitVaults: []string{"secret"}})
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func TestSearchAllDefaultSkipsExplicit(t *testing.T) {
	set := aggregateSet(t)
	groups, err := set.SearchAll(SearchOpts{Query: "needle"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	hitVaults := map[string]int{}
	for _, g := range groups {
		hitVaults[g.VaultID] = len(g.Hits)
	}
	if hitVaults["alpha"] != 1 || hitVaults["beta"] != 1 {
		t.Errorf("expected alpha+beta to match: %v", hitVaults)
	}
	if _, present := hitVaults["secret"]; present {
		t.Errorf("explicit-only 'secret' should be skipped by default: %v", hitVaults)
	}
}

func TestSearchAllHonorsExplicitWhenNamed(t *testing.T) {
	set := aggregateSet(t)
	groups, err := set.SearchAll(SearchOpts{Query: "needle"}, []string{"secret"})
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || groups[0].VaultID != "secret" || len(groups[0].Hits) != 1 {
		t.Errorf("naming 'secret' should search exactly it: %+v", groups)
	}
}

func TestStatsAllAndTagsAll(t *testing.T) {
	set := aggregateSet(t)

	stats, err := set.StatsAll(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(stats) != 2 { // alpha + beta, secret excluded
		t.Fatalf("StatsAll default groups = %d, want 2", len(stats))
	}
	for _, g := range stats {
		if g.Stats.Notes != 1 {
			t.Errorf("vault %s notes = %d, want 1", g.VaultID, g.Stats.Notes)
		}
	}

	tags, err := set.TagsAll(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range tags {
		if len(g.Tags) != 1 || g.Tags[0].Tag != g.VaultID {
			t.Errorf("vault %s tags = %+v, want [%s]", g.VaultID, g.Tags, g.VaultID)
		}
	}
}

func TestSelectUnknownVaultErrors(t *testing.T) {
	set := aggregateSet(t)
	if _, err := set.SearchAll(SearchOpts{Query: "x"}, []string{"nope"}); err == nil {
		t.Error("SearchAll with an unknown vaultId should error")
	}
}
