package vault

// Read operations (IMPLEMENTATION-PLAN.md §5, all AuthorityLocalRead). Each is a
// (*Vault) method taking vault-relative paths, routed through resolvePath, and
// excluding `.obsidian/` and `.trash/` from any walk. They return plain Go
// values; app.go wraps them in the §7 envelope.

import (
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// recentLimit caps how many recently-modified notes get_vault_stats reports.
const recentLimit = 10

// RecentNote is one entry in VaultStats.Recent.
type RecentNote struct {
	Path     string `json:"path"`
	Modified string `json:"modified"` // RFC3339, UTC
}

// VaultStats is the result of get_vault_stats: counts, total note bytes, and the
// most-recently-modified notes.
type VaultStats struct {
	Notes   int          `json:"notes"`
	Folders int          `json:"folders"`
	Size    int64        `json:"size"` // sum of note (.md) sizes in bytes
	Recent  []RecentNote `json:"recent"`
}

// Stats walks the vault once, counting notes and folders, summing note sizes,
// and collecting the most-recently-modified notes.
func (v *Vault) Stats() (VaultStats, error) {
	st := VaultStats{Recent: []RecentNote{}}
	type cand struct {
		path string
		mod  time.Time
	}
	var recents []cand
	err := filepath.WalkDir(v.AbsPath, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != v.AbsPath && (d.Name() == obsidianDir || d.Name() == trashDir) {
				return filepath.SkipDir
			}
			if p != v.AbsPath {
				st.Folders++
			}
			return nil
		}
		if !isMarkdown(d.Name()) {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		st.Notes++
		st.Size += info.Size()
		rel, _ := filepath.Rel(v.AbsPath, p)
		recents = append(recents, cand{filepath.ToSlash(rel), info.ModTime()})
		return nil
	})
	if err != nil {
		return VaultStats{}, err
	}
	sort.Slice(recents, func(i, j int) bool { return recents[i].mod.After(recents[j].mod) })
	for i, c := range recents {
		if i >= recentLimit {
			break
		}
		st.Recent = append(st.Recent, RecentNote{Path: c.path, Modified: c.mod.UTC().Format(time.RFC3339)})
	}
	return st, nil
}

// DirListing is the result of list_directory: child directories and files of one
// level, as vault-relative slash paths.
type DirListing struct {
	Dirs  []string `json:"dirs"`
	Files []string `json:"files"`
}

// ListDirectory lists one directory level (rel == "" is the vault root),
// returning vault-relative paths. `.obsidian/` and `.trash/` are hidden.
func (v *Vault) ListDirectory(rel string) (DirListing, error) {
	abs, err := v.resolvePath(rel)
	if err != nil {
		return DirListing{}, err
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return DirListing{}, err
	}
	out := DirListing{Dirs: []string{}, Files: []string{}}
	base := strings.Trim(filepath.ToSlash(filepath.Clean(rel)), "/.")
	for _, e := range entries {
		name := e.Name()
		fi, serr := os.Stat(filepath.Join(abs, name))
		if serr != nil {
			continue
		}
		child := path.Join(base, name)
		if fi.IsDir() {
			if name == obsidianDir || name == trashDir {
				continue
			}
			out.Dirs = append(out.Dirs, child)
		} else {
			out.Files = append(out.Files, child)
		}
	}
	sort.Strings(out.Dirs)
	sort.Strings(out.Files)
	return out, nil
}

// TagCount is one entry in the list_all_tags result.
type TagCount struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

// AllTags aggregates frontmatter `tags` (and singular `tag`) across every note,
// counting each tag once per note. Inline `#hashtags` in body text are not yet
// indexed (a documented Phase-1 limitation — manage_tags stores frontmatter
// tags, so this mirrors that source of truth).
func (v *Vault) AllTags() ([]TagCount, error) {
	counts := make(map[string]int)
	err := v.walkNotes(func(rel string, _ fs.DirEntry) error {
		raw, rerr := os.ReadFile(filepath.Join(v.AbsPath, filepath.FromSlash(rel)))
		if rerr != nil {
			return nil
		}
		fm, _, _, ferr := splitFrontmatter(raw)
		if ferr != nil {
			return nil
		}
		for _, t := range tagsFromFrontmatter(fm) {
			counts[t]++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]TagCount, 0, len(counts))
	for t, c := range counts {
		out = append(out, TagCount{Tag: t, Count: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Tag < out[j].Tag
	})
	return out, nil
}

// tagsFromFrontmatter normalizes the `tags`/`tag` frontmatter fields to a
// deduplicated, `#`-stripped list. Accepts a YAML list of strings or a single
// string (space/comma separated, the other Obsidian convention).
func tagsFromFrontmatter(fm map[string]any) []string {
	var raw []string
	collect := func(val any) {
		switch t := val.(type) {
		case string:
			for _, p := range strings.FieldsFunc(t, func(r rune) bool {
				return r == ',' || r == ' ' || r == '\t'
			}) {
				raw = append(raw, p)
			}
		case []any:
			for _, item := range t {
				if s, ok := item.(string); ok {
					raw = append(raw, s)
				}
			}
		}
	}
	collect(fm["tags"])
	collect(fm["tag"])

	seen := make(map[string]bool)
	out := make([]string, 0, len(raw))
	for _, t := range raw {
		t = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(t), "#"))
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

// NoteInfo is one entry in the get_notes_info result.
type NoteInfo struct {
	Path           string `json:"path"`
	Size           int64  `json:"size"`
	Modified       string `json:"modified"` // RFC3339, UTC
	HasFrontmatter bool   `json:"hasFrontmatter"`
	ObsidianURI    string `json:"obsidianUri"`
}

// NotesInfo returns metadata for each path that exists; missing or invalid paths
// are omitted (IMPLEMENTATION-PLAN.md §5), never erroring the whole call.
func (v *Vault) NotesInfo(paths []string) ([]NoteInfo, error) {
	out := make([]NoteInfo, 0, len(paths))
	for _, rel := range paths {
		abs, err := v.resolvePath(rel)
		if err != nil {
			continue
		}
		fi, err := os.Stat(abs)
		if err != nil || fi.IsDir() {
			continue
		}
		raw, _ := os.ReadFile(abs)
		_, _, hadFM, _ := splitFrontmatter(raw)
		out = append(out, NoteInfo{
			Path:           cleanRel(rel),
			Size:           fi.Size(),
			Modified:       fi.ModTime().UTC().Format(time.RFC3339),
			HasFrontmatter: hadFM,
			ObsidianURI:    v.obsidianURI(rel),
		})
	}
	return out, nil
}

// Note is the result of read_note: parsed frontmatter (an empty object when
// none) and the body with the YAML block removed.
type Note struct {
	Frontmatter map[string]any `json:"frontmatter"`
	Content     string         `json:"content"`
}

// ReadNote reads a single note, splitting frontmatter from body.
func (v *Vault) ReadNote(rel string) (Note, error) {
	abs, err := v.resolvePath(rel)
	if err != nil {
		return Note{}, err
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return Note{}, err
	}
	fm, body, _, err := splitFrontmatter(raw)
	if err != nil {
		return Note{}, err
	}
	return Note{Frontmatter: fm, Content: body}, nil
}

// Frontmatter returns just a note's parsed frontmatter (empty object when none).
func (v *Vault) Frontmatter(rel string) (map[string]any, error) {
	abs, err := v.resolvePath(rel)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	fm, _, _, err := splitFrontmatter(raw)
	if err != nil {
		return nil, err
	}
	return fm, nil
}

// MultiNote is one successful read in a ReadResult.
type MultiNote struct {
	Path        string         `json:"path"`
	Frontmatter map[string]any `json:"frontmatter,omitempty"`
	Content     string         `json:"content,omitempty"`
}

// MultiErr is one failed read in a ReadResult.
type MultiErr struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

// ReadResult is the result of read_multiple_notes: the successes and failures
// partitioned, so a mix of existing and missing paths never errors the call.
type ReadResult struct {
	OK  []MultiNote `json:"ok"`
	Err []MultiErr  `json:"err"`
}

// ReadMultiple reads each path, partitioning successes from failures. The
// include flags select which fields populate each success entry.
func (v *Vault) ReadMultiple(paths []string, includeContent, includeFrontmatter bool) ReadResult {
	res := ReadResult{OK: []MultiNote{}, Err: []MultiErr{}}
	for _, rel := range paths {
		abs, err := v.resolvePath(rel)
		if err != nil {
			res.Err = append(res.Err, MultiErr{Path: cleanRel(rel), Error: err.Error()})
			continue
		}
		raw, err := os.ReadFile(abs)
		if err != nil {
			res.Err = append(res.Err, MultiErr{Path: cleanRel(rel), Error: "not found"})
			continue
		}
		fm, body, _, ferr := splitFrontmatter(raw)
		if ferr != nil {
			res.Err = append(res.Err, MultiErr{Path: cleanRel(rel), Error: ferr.Error()})
			continue
		}
		mn := MultiNote{Path: cleanRel(rel)}
		if includeFrontmatter {
			mn.Frontmatter = fm
		}
		if includeContent {
			mn.Content = body
		}
		res.OK = append(res.OK, mn)
	}
	return res
}

// obsidianURI builds the deep link Obsidian recognizes:
// obsidian://open?vault=<Name>&file=<rel-no-ext>, each value percent-encoded the
// way JS encodeURIComponent does (spaces as %20, "/" as %2F).
func (v *Vault) obsidianURI(rel string) string {
	file := cleanRel(rel)
	file = strings.TrimSuffix(file, path.Ext(file))
	return "obsidian://open?vault=" + encodeURIComponent(v.Name) + "&file=" + encodeURIComponent(file)
}

// encodeURIComponent escapes s like JS encodeURIComponent: url.QueryEscape, but
// with "+" rewritten to "%20" so spaces round-trip through Obsidian's URI parser.
func encodeURIComponent(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

// cleanRel normalizes a vault-relative path for display/echo: slash-separated,
// cleaned, no leading "./".
func cleanRel(rel string) string {
	c := filepath.ToSlash(filepath.Clean(strings.TrimSpace(rel)))
	return strings.TrimPrefix(c, "./")
}
