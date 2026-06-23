// Package vault is the PURE core of the obsidian extension: vault discovery, id
// normalization/disambiguation, path confinement, and every read/write/move/
// delete operation on vault notes. It imports NO terva SDK — only stdlib (plus
// internal/config and internal/extutil) — so all of it is unit-testable against
// temp fixture vaults without starting the extension (IMPLEMENTATION-PLAN.md §4, §11).
//
// File layout (the operations are split for readability; all share `package vault`):
//
//	vault.go            VaultSet, Vault, Discover, Resolve, path confinement
//	ids.go              vaultID normalization + collision disambiguation
//	ops_read.go         get_vault_stats, list_directory, list_all_tags,
//	                    get_notes_info, get_frontmatter, read_note, read_multiple_notes
//	ops_write.go        write_note, patch_note, update_frontmatter, manage_tags
//	ops_move_delete.go  move_note, move_file, delete_note
//	frontmatter.go      split/join YAML frontmatter (round-trip safe)
//	search.go           search_notes (walk + scan)
package vault

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"terva-ext-obsidian/internal/config"
)

// ErrUnknownVault is returned by Resolve when no vault matches the given id.
var ErrUnknownVault = errors.New("obsidian: unknown vaultId")

// ErrPathEscape is returned by resolvePath when a vault-relative path would
// escape its vault — via "..", an absolute path, or a symlink that resolves
// outside the vault root. This is the extension's central safety boundary
// (IMPLEMENTATION-PLAN.md §6).
var ErrPathEscape = errors.New("obsidian: path escapes the vault")

// Directories excluded from every vault walk (stats, tags, search): Obsidian's
// own config dir and the local trash. resolvePath still permits addressing them
// directly (e.g. a future restore-from-trash), but discovery/aggregation skip
// them.
const (
	obsidianDir = ".obsidian"
	trashDir    = ".trash"
)

// Vault is one discovered Obsidian vault.
type Vault struct {
	ID      string // stable, normalized id (see ids.go)
	Name    string // original directory name
	Root    string // the configured root it was found under ("" for an explicit vault)
	AbsPath string // absolute path to the vault directory
	// ExplicitOnly marks a vault that is accessible by exact vaultId but excluded
	// from cross-vault aggregates and never used as an implicit default (config
	// `explicitVaults` — IMPLEMENTATION-PLAN.md §3/§5). Fully-hidden vaults
	// (config `excludeVaults`) are dropped during discovery, not flagged.
	ExplicitOnly bool
}

// VaultSet is the immutable result of discovery: every vault keyed by id, in a
// stable order, plus the configured default id.
type VaultSet struct {
	byID      map[string]*Vault
	order     []string // ids, sorted by AbsPath (stable across restarts)
	defaultID string
}

// Discover builds a VaultSet from config: scan each root for immediate
// subdirectories containing a `.obsidian/` folder, add the explicit `vaults`
// paths, normalize ids, and disambiguate collisions. Vaults are de-duplicated by
// absolute path (a vault reachable both ways is added once) and the resulting ids
// are stable and order-independent (sort happens in newVaultSet; disambiguation
// derives ids from each vault's own path).
//
// A missing or unreadable root is skipped silently rather than failing the whole
// scan — a stale path in config shouldn't take the extension down. The result
// may legitimately be empty (first run, before the user configures roots).
func Discover(cfg config.Config) (*VaultSet, error) {
	var vaults []*Vault
	seen := make(map[string]bool)
	add := func(name, root, abs string) {
		if seen[abs] {
			return
		}
		seen[abs] = true
		vaults = append(vaults, &Vault{Name: name, Root: root, AbsPath: abs})
	}

	for _, root := range cfg.Roots {
		absRoot, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		entries, err := os.ReadDir(absRoot)
		if err != nil {
			continue // missing/unreadable root — skip
		}
		for _, e := range entries {
			child := filepath.Join(absRoot, e.Name())
			// Stat (not DirEntry.IsDir) so a symlinked vault directory counts.
			if fi, err := os.Stat(child); err != nil || !fi.IsDir() {
				continue
			}
			if !isVault(child) {
				continue
			}
			add(e.Name(), absRoot, child)
		}
	}

	// Explicit out-of-root vault paths. These are opt-in, so we accept any
	// existing directory (a `.obsidian/` is not required — the user named it).
	for _, p := range cfg.Vaults {
		abs, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
			continue
		}
		add(filepath.Base(abs), "", abs)
	}

	disambiguate(vaults)

	// Apply the exclusion policy by id (post-disambiguation, so patterns match the
	// stable ids list_vaults shows): drop hard-hidden vaults entirely, flag
	// explicit-only ones (IMPLEMENTATION-PLAN.md §3).
	kept := vaults[:0]
	for _, v := range vaults {
		if matchesAnyGlob(v.ID, cfg.ExcludeVaults) {
			continue
		}
		v.ExplicitOnly = matchesAnyGlob(v.ID, cfg.ExplicitVaults)
		kept = append(kept, v)
	}
	return newVaultSet(kept, cfg.DefaultVaultID), nil
}

// isVault reports whether dir is an Obsidian vault: it contains a `.obsidian/`
// directory (the marker every vault has — IMPLEMENTATION-PLAN.md §3).
func isVault(dir string) bool {
	fi, err := os.Stat(filepath.Join(dir, obsidianDir))
	return err == nil && fi.IsDir()
}

// newVaultSet assembles a VaultSet from already-discovered, id-assigned vaults.
// Provided so Discover (and tests) share the indexing/ordering logic.
func newVaultSet(vaults []*Vault, defaultID string) *VaultSet {
	s := &VaultSet{byID: make(map[string]*Vault, len(vaults)), defaultID: defaultID}
	sort.Slice(vaults, func(i, j int) bool { return vaults[i].AbsPath < vaults[j].AbsPath })
	for _, v := range vaults {
		s.byID[v.ID] = v
		s.order = append(s.order, v.ID)
	}
	return s
}

// List returns the vaults in stable order.
func (s *VaultSet) List() []*Vault {
	out := make([]*Vault, 0, len(s.order))
	for _, id := range s.order {
		out = append(out, s.byID[id])
	}
	return out
}

// DefaultID returns the configured default vault id (may be "").
func (s *VaultSet) DefaultID() string { return s.defaultID }

// AggregateVaults returns the vaults eligible for cross-vault aggregation: every
// discovered vault except the ExplicitOnly ones, in stable order. The
// *_all_vaults tools use this as their default selection.
func (s *VaultSet) AggregateVaults() []*Vault {
	out := make([]*Vault, 0, len(s.order))
	for _, id := range s.order {
		if v := s.byID[id]; !v.ExplicitOnly {
			out = append(out, v)
		}
	}
	return out
}

// Select resolves an explicit list of vault ids (explicit-only vaults are allowed
// when named), or — when ids is empty — returns AggregateVaults(). A single
// unknown id fails the whole selection so the caller learns the valid ids.
func (s *VaultSet) Select(ids []string) ([]*Vault, error) {
	if len(ids) == 0 {
		return s.AggregateVaults(), nil
	}
	out := make([]*Vault, 0, len(ids))
	for _, id := range ids {
		v, err := s.Resolve(id)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// Resolve maps a vaultId to its vault. An empty id falls back to the configured
// default (IMPLEMENTATION-PLAN.md §5). A miss returns ErrUnknownVault wrapped
// with the list of valid ids so the model can self-correct.
func (s *VaultSet) Resolve(id string) (*Vault, error) {
	if id == "" {
		id = s.defaultID
	}
	if id == "" {
		return nil, fmt.Errorf("%w: no vaultId given and no defaultVaultId configured; valid ids: %s",
			ErrUnknownVault, strings.Join(s.order, ", "))
	}
	if v, ok := s.byID[id]; ok {
		return v, nil
	}
	return nil, fmt.Errorf("%w: %q; valid ids: %s", ErrUnknownVault, id, strings.Join(s.order, ", "))
}

// resolvePath maps a vault-relative path to an absolute path INSIDE the vault,
// rejecting every escape: absolute inputs, ".." traversal, and symlinks that
// resolve outside the vault root. This is the single most important safety
// boundary in the extension (IMPLEMENTATION-PLAN.md §6) — every path/oldPath/
// newPath argument MUST pass through it before any filesystem access.
//
// An empty (or "."/"/") path resolves to the vault root itself, which the
// directory/stat ops use to address the whole vault.
func (v *Vault) resolvePath(rel string) (string, error) {
	rel = filepath.FromSlash(strings.TrimSpace(rel))
	if rel == "" {
		return v.AbsPath, nil
	}
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("%w: %q is an absolute path", ErrPathEscape, rel)
	}
	clean := filepath.Clean(rel)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %q", ErrPathEscape, rel)
	}
	abs := filepath.Join(v.AbsPath, clean)
	if !within(v.AbsPath, abs) {
		return "", fmt.Errorf("%w: %q", ErrPathEscape, rel)
	}

	// Symlink confinement: resolve symlinks on the deepest existing ancestor of
	// the target (the leaf may not exist yet — a write target) and re-check that
	// the real path is still inside the vault's real root. This catches a
	// symlinked entry (or parent) that points outside the vault.
	real, rerr := evalExistingPrefix(abs)
	if rerr == nil {
		realRoot, err := filepath.EvalSymlinks(v.AbsPath)
		if err != nil {
			realRoot = v.AbsPath
		}
		if !within(realRoot, real) {
			return "", fmt.Errorf("%w: %q resolves outside the vault via a symlink", ErrPathEscape, rel)
		}
	}
	return abs, nil
}

// within reports whether target is root itself or lexically nested under it.
func within(root, target string) bool {
	return target == root || strings.HasPrefix(target, root+string(filepath.Separator))
}

// evalExistingPrefix resolves symlinks on the longest existing prefix of p and
// re-joins the (non-existent) remainder, so a write target whose leaf doesn't
// exist yet can still be confinement-checked. It errors only if no ancestor
// exists at all.
func evalExistingPrefix(p string) (string, error) {
	cur := p
	var tail []string
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			full := resolved
			for i := len(tail) - 1; i >= 0; i-- {
				full = filepath.Join(full, tail[i])
			}
			return full, nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", fmt.Errorf("no existing prefix of %q", p)
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

// isMarkdown reports whether name is an Obsidian note (a `.md` file).
func isMarkdown(name string) bool {
	return strings.HasSuffix(strings.ToLower(name), ".md")
}

// walkNotes visits every `.md` note in the vault (excluding `.obsidian/` and
// `.trash/`), calling fn with the vault-relative, forward-slash path and the
// entry. Shared by stats, tag aggregation, and search.
func (v *Vault) walkNotes(fn func(rel string, d fs.DirEntry) error) error {
	return filepath.WalkDir(v.AbsPath, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != v.AbsPath && (d.Name() == obsidianDir || d.Name() == trashDir) {
				return filepath.SkipDir
			}
			return nil
		}
		if !isMarkdown(d.Name()) {
			return nil
		}
		rel, rerr := filepath.Rel(v.AbsPath, p)
		if rerr != nil {
			return nil
		}
		return fn(filepath.ToSlash(rel), d)
	})
}
