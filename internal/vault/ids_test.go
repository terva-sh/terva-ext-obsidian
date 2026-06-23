package vault

import "testing"

// TestVaultID pins the id-normalization rule — lowercase, collapse each run of
// non-[a-z0-9] to a single "_", trim. The cases mirror a representative set of
// Obsidian vault directory names.
func TestVaultID(t *testing.T) {
	cases := []struct{ name, want string }{
		{"Personal", "personal"},
		{"R18", "r18"},
		{"R18 - Miscellaneous", "r18_miscellaneous"},
		{"R18 - TuesdayGardenClub", "r18_tuesdaygardenclub"},
		{"R18 - Zyphr", "r18_zyphr"},
		{"Star Citizen", "star_citizen"},
		{"World Building", "world_building"},
		{"silas-vault", "silas_vault"},
		// edge cases the rule must handle
		{"___Trimmed___", "trimmed"},
		{"Café Notes", "caf_notes"},
		{"a.b.c", "a_b_c"},
	}
	for _, c := range cases {
		if got := vaultID(c.name); got != c.want {
			t.Errorf("vaultID(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}

// TODO(core): add the broader fixture-based tests from §11 in vault_test.go —
// conflict disambiguation across two roots, path-traversal confinement
// (../outside.md, absolute, symlink escape), frontmatter round-trip,
// write/patch/move/delete behavior, read_multiple mix, search matchCount.
