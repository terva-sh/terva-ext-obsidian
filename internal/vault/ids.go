package vault

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"regexp"
	"strings"
)

// nonAlnum matches every run of characters that are NOT a lowercase letter or
// digit. vaultID collapses each such run to a single underscore.
var nonAlnum = regexp.MustCompile(`[^a-z0-9]+`)

// vaultID derives a stable id from a vault's directory name: lowercase, then
// collapse every run of non-[a-z0-9] characters to a single "_", then trim
// leading/trailing "_". This is the ONE place the rule lives (IMPLEMENTATION-PLAN.md
// §3.1), so it is easy to revisit.
//
//	"Personal"              -> "personal"
//	"R18 - Miscellaneous"   -> "r18_miscellaneous"
//	"silas-vault"           -> "silas_vault"
func vaultID(name string) string {
	return strings.Trim(nonAlnum.ReplaceAllString(strings.ToLower(name), "_"), "_")
}

// disambiguate resolves id collisions among discovered vaults, in place, per the
// deterministic scheme in IMPLEMENTATION-PLAN.md §3.2:
//
//  1. Compute the bare vaultID for every vault.
//  2. For any id shared by 2+ vaults (from different roots), prefix each
//     colliding vault with the normalized basename of its root dir
//     (`<root_basename>_<bareid>`); vaults with unique ids keep the bare id.
//  3. If root basenames also collide, walk UP the root path adding segments
//     until unique; final fallback is `<bareid>_<short-hash-of-abs-root>`.
//
// Ids must be stable across restarts, so callers must pass the vaults sorted by
// absolute path before assigning (disambiguation is then order-independent).
func disambiguate(vaults []*Vault) {
	// Step 1: bare ids (guarding the degenerate all-punctuation name → "").
	for _, v := range vaults {
		if v.ID = vaultID(v.Name); v.ID == "" {
			v.ID = "vault"
		}
	}
	// Steps 2–3: resolve each colliding group by prefixing root path segments.
	for _, grp := range duplicateGroups(vaults) {
		resolveCollision(grp)
	}
	// Guarantee global uniqueness: any residual duplicate (root segments also
	// collided, or a disambiguated id landed on another group) gets the
	// `<id>_<short-hash-of-abs-path>` fallback. Abs paths are unique, so this
	// always terminates the collision.
	for _, grp := range duplicateGroups(vaults) {
		for _, v := range grp {
			v.ID = strings.Trim(v.ID, "_") + "_" + shortHash(v.AbsPath)
		}
	}
}

// duplicateGroups returns the groups of vaults that currently share an id (only
// groups of 2+), in first-seen order so the result is deterministic.
func duplicateGroups(vaults []*Vault) [][]*Vault {
	byID := make(map[string][]*Vault)
	for _, v := range vaults {
		byID[v.ID] = append(byID[v.ID], v)
	}
	var out [][]*Vault
	emitted := make(map[string]bool)
	for _, v := range vaults {
		if len(byID[v.ID]) > 1 && !emitted[v.ID] {
			emitted[v.ID] = true
			out = append(out, byID[v.ID])
		}
	}
	return out
}

// resolveCollision rewrites the ids of one colliding group by prefixing an
// increasing number of trailing segments of each vault's root path until the
// group is internally unique: `<root_segments>_<bareid>`. Each vault's "root"
// is its configured root, or its parent directory for an explicit vault. If the
// segments never separate them (identical tails up to the search depth), the ids
// are left as-is and the global hash pass in disambiguate makes them unique.
func resolveCollision(grp []*Vault) {
	bare := grp[0].ID
	rootOf := func(v *Vault) string {
		if v.Root != "" {
			return v.Root
		}
		return filepath.Dir(v.AbsPath)
	}
	for depth := 1; depth <= 8; depth++ {
		ids := make([]string, len(grp))
		counts := make(map[string]int)
		for i, v := range grp {
			segs := pathSegments(rootOf(v))
			n := min(depth, len(segs))
			prefix := ""
			if n > 0 {
				prefix = vaultID(strings.Join(segs[len(segs)-n:], "_"))
			}
			id := strings.Trim(prefix+"_"+bare, "_")
			if id == "" {
				id = bare
			}
			ids[i] = id
			counts[id]++
		}
		unique := true
		for _, c := range counts {
			if c > 1 {
				unique = false
				break
			}
		}
		if unique {
			for i, v := range grp {
				v.ID = ids[i]
			}
			return
		}
	}
}

// pathSegments splits a path into its non-empty components (slash-normalized).
func pathSegments(p string) []string {
	p = strings.Trim(filepath.ToSlash(filepath.Clean(p)), "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

// shortHash is an 8-hex-char digest of s, used as a last-resort id suffix.
func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:4])
}

// matchesAnyGlob reports whether id matches any of the (case-insensitive)
// filepath.Match glob patterns. Used to apply the exclude/explicit vault policy
// against the stable vault id (so e.g. "r18*" covers every R18 vault).
func matchesAnyGlob(id string, patterns []string) bool {
	id = strings.ToLower(id)
	for _, p := range patterns {
		p = strings.ToLower(strings.TrimSpace(p))
		if p == "" {
			continue
		}
		if ok, err := filepath.Match(p, id); err == nil && ok {
			return true
		}
	}
	return false
}
