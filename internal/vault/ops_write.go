package vault

// Mutation operations (IMPLEMENTATION-PLAN.md §5/§6, Phase 2). These touch vault
// paths OUTSIDE the terva workspace, so the tools that expose them declare
// AuthorityExternalMutate (the host prompts in ask/workspace modes). Every path
// goes through resolvePath first; frontmatter is preserved via frontmatter.go;
// every write is atomic (temp file + rename) so a crash can't truncate a note.
//
// NOTE on frontmatter key order: joinFrontmatter re-emits keys in sorted order
// (the yaml.v3 map encoding). The first write to a hand-authored note therefore
// alphabetizes its frontmatter keys; it's deterministic thereafter. The body is
// never reordered or reformatted.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// WriteMode selects how WriteNote combines new content with any existing note.
type WriteMode string

const (
	ModeOverwrite WriteMode = "overwrite"
	ModeAppend    WriteMode = "append"
	ModePrepend   WriteMode = "prepend"
)

// WriteResult is the result of write_note.
type WriteResult struct {
	Success bool   `json:"success"`
	Path    string `json:"path"`
	Message string `json:"message"`
}

// WriteNote writes a note in one of three modes:
//   - overwrite: replace the whole file with frontmatter (if given) + content.
//   - append: keep the existing note's frontmatter, add content to the end of
//     the body. A `frontmatter` arg merges into the existing frontmatter.
//   - prepend: same, but insert content at the START of the body — i.e. AFTER
//     the YAML frontmatter block, never before it.
//
// append/prepend on a missing file create it from content (+ frontmatter), so
// "write_note" always yields the note. Parent directories are created as needed.
func (v *Vault) WriteNote(rel, content string, frontmatter map[string]any, mode WriteMode) (WriteResult, error) {
	abs, err := v.resolvePath(rel)
	if err != nil {
		return WriteResult{}, err
	}
	if mode == "" {
		mode = ModeOverwrite
	}

	var out []byte
	switch mode {
	case ModeOverwrite:
		out, err = joinFrontmatter(frontmatter, content)
	case ModeAppend, ModePrepend:
		// A missing file is treated as an empty existing note, so creating and
		// extending share one path (and the same newline-seam behavior).
		fm := map[string]any{}
		body := ""
		if existing, rerr := os.ReadFile(abs); rerr == nil {
			var ferr error
			if fm, body, _, ferr = splitFrontmatter(existing); ferr != nil {
				return WriteResult{}, ferr
			}
		} else if !os.IsNotExist(rerr) {
			return WriteResult{}, rerr
		}
		for k, val := range frontmatter { // merge supplied keys into existing
			fm[k] = val
		}
		if mode == ModeAppend {
			body = appendBody(body, content)
		} else {
			body = prependBody(body, content)
		}
		out, err = joinFrontmatter(fm, body)
	default:
		return WriteResult{}, fmt.Errorf("write_note: unknown mode %q (want overwrite|append|prepend)", mode)
	}
	if err != nil {
		return WriteResult{}, err
	}
	if err := v.atomicWrite(abs, out); err != nil {
		return WriteResult{}, err
	}
	return WriteResult{Success: true, Path: cleanRel(rel), Message: "wrote " + cleanRel(rel) + " (" + string(mode) + ")"}, nil
}

// appendBody adds content after the existing body, guaranteeing a newline seam.
func appendBody(body, content string) string {
	if body != "" && !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	return body + ensureTrailingNL(content)
}

// prependBody adds content before the existing body (the join then places the
// frontmatter block ahead of all of it), guaranteeing a newline seam.
func prependBody(body, content string) string {
	return ensureTrailingNL(content) + body
}

func ensureTrailingNL(s string) string {
	if s == "" || strings.HasSuffix(s, "\n") {
		return s
	}
	return s + "\n"
}

// PatchResult is the result of patch_note.
type PatchResult struct {
	Success    bool   `json:"success"`
	Path       string `json:"path"`
	MatchCount int    `json:"matchCount"`
	Message    string `json:"message"`
}

// PatchNote does an exact-string replace over the whole file (frontmatter
// included). matchCount is the exact occurrence count of `find`. When `find`
// is absent the file is left UNTOUCHED and Success is false (a soft no-op, not
// an error). replaceAll replaces every occurrence; otherwise only the first.
func (v *Vault) PatchNote(rel, find, replace string, replaceAll bool) (PatchResult, error) {
	if find == "" {
		return PatchResult{}, fmt.Errorf("patch_note: 'find' must not be empty")
	}
	abs, err := v.resolvePath(rel)
	if err != nil {
		return PatchResult{}, err
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return PatchResult{}, err
	}
	content := string(raw)
	count := strings.Count(content, find)
	if count == 0 {
		return PatchResult{Success: false, Path: cleanRel(rel), MatchCount: 0,
			Message: "no occurrences of the search string; file unchanged"}, nil
	}
	n, desc := 1, "first occurrence"
	if replaceAll {
		n, desc = -1, fmt.Sprintf("all %d occurrences", count)
	}
	updated := strings.Replace(content, find, replace, n)
	if err := v.atomicWrite(abs, []byte(updated)); err != nil {
		return PatchResult{}, err
	}
	return PatchResult{Success: true, Path: cleanRel(rel), MatchCount: count, Message: "replaced " + desc}, nil
}

// FrontmatterResult is the result of update_frontmatter.
type FrontmatterResult struct {
	Success     bool           `json:"success"`
	Path        string         `json:"path"`
	Frontmatter map[string]any `json:"frontmatter"`
	Message     string         `json:"message"`
}

// UpdateFrontmatter edits a note's frontmatter, preserving the body.
//   - merge=true (default): each field is added/overwritten; a field whose value
//     is null DELETES that key.
//   - merge=false: the entire frontmatter is REPLACED by fields (destructive).
func (v *Vault) UpdateFrontmatter(rel string, fields map[string]any, merge bool) (FrontmatterResult, error) {
	abs, err := v.resolvePath(rel)
	if err != nil {
		return FrontmatterResult{}, err
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return FrontmatterResult{}, err
	}
	fm, body, _, ferr := splitFrontmatter(raw)
	if ferr != nil {
		return FrontmatterResult{}, ferr
	}

	var msg string
	if merge {
		for k, val := range fields {
			if val == nil {
				delete(fm, k)
			} else {
				fm[k] = val
			}
		}
		msg = "merged frontmatter fields"
	} else {
		fm = fields
		if fm == nil {
			fm = map[string]any{}
		}
		msg = "replaced entire frontmatter (merge=false)"
	}
	out, err := joinFrontmatter(fm, body)
	if err != nil {
		return FrontmatterResult{}, err
	}
	if err := v.atomicWrite(abs, out); err != nil {
		return FrontmatterResult{}, err
	}
	return FrontmatterResult{Success: true, Path: cleanRel(rel), Frontmatter: fm, Message: msg}, nil
}

// TagsResult is the result of manage_tags.
type TagsResult struct {
	Success     bool     `json:"success"`
	Path        string   `json:"path"`
	CurrentTags []string `json:"currentTags"`
	Message     string   `json:"message"`
}

// ManageTags edits the frontmatter `tags` array. action add unions, remove
// subtracts, list is read-only; all return the resulting tag set as currentTags.
// Tags are consolidated into `tags` (any singular `tag` key is dropped).
func (v *Vault) ManageTags(rel, action string, tags []string) (TagsResult, error) {
	abs, err := v.resolvePath(rel)
	if err != nil {
		return TagsResult{}, err
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return TagsResult{}, err
	}
	fm, body, _, ferr := splitFrontmatter(raw)
	if ferr != nil {
		return TagsResult{}, ferr
	}
	current := tagsFromFrontmatter(fm) // already normalized + deduped

	switch action {
	case "", "list":
		return TagsResult{Success: true, Path: cleanRel(rel), CurrentTags: current,
			Message: fmt.Sprintf("%d tag(s)", len(current))}, nil
	case "add":
		current = unionTags(current, normalizeTags(tags))
	case "remove":
		current = removeTags(current, normalizeTags(tags))
	default:
		return TagsResult{}, fmt.Errorf("manage_tags: unknown action %q (want add|remove|list)", action)
	}

	delete(fm, "tag")
	if len(current) == 0 {
		delete(fm, "tags")
	} else {
		fm["tags"] = current
	}
	out, err := joinFrontmatter(fm, body)
	if err != nil {
		return TagsResult{}, err
	}
	if err := v.atomicWrite(abs, out); err != nil {
		return TagsResult{}, err
	}
	return TagsResult{Success: true, Path: cleanRel(rel), CurrentTags: current,
		Message: fmt.Sprintf("%s; %d tag(s) now", action, len(current))}, nil
}

// normalizeTags trims, strips a leading '#', drops empties, and dedupes.
func normalizeTags(tags []string) []string {
	seen := make(map[string]bool)
	out := []string{}
	for _, t := range tags {
		t = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(t), "#"))
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

// unionTags appends add's new tags after existing, preserving order, no dupes.
func unionTags(existing, add []string) []string {
	seen := make(map[string]bool, len(existing))
	out := make([]string, 0, len(existing)+len(add))
	for _, t := range existing {
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	for _, t := range add {
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}

// removeTags returns existing minus everything in remove, order preserved.
func removeTags(existing, remove []string) []string {
	drop := make(map[string]bool, len(remove))
	for _, t := range remove {
		drop[t] = true
	}
	out := []string{}
	for _, t := range existing {
		if !drop[t] {
			out = append(out, t)
		}
	}
	return out
}

// atomicWrite writes data to abs via a same-directory temp file + rename, so a
// reader never sees a partial note and a crash can't truncate the original. It
// creates parent dirs and preserves an existing file's permission bits.
func (v *Vault) atomicWrite(abs string, data []byte) error {
	dir := filepath.Dir(abs)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	perm := os.FileMode(0o644)
	if fi, err := os.Stat(abs); err == nil {
		perm = fi.Mode().Perm()
	}
	tmp, err := os.CreateTemp(dir, ".obsidian-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // harmless no-op once renamed away
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpName, perm) // best-effort (drvfs on /mnt/c ignores it)
	return os.Rename(tmpName, abs)
}
