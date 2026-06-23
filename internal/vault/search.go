package vault

// search_notes (IMPLEMENTATION-PLAN.md §5/§6). Walk the vault (excluding
// `.obsidian/` and `.trash/`), scan note content and/or frontmatter, return
// descriptive-keyed hits — NOT mcpvault's abbreviated p/t/ex/mc/ln keys.
//
// matchCount is the exact substring-occurrence count of the query across the
// searched regions (the SAME definition patch_note will use; §6). A straight
// walk+scan; an index is deferred until it's measurably slow (§12.5).

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"terva-ext-obsidian/internal/extutil"
)

// defaultSearchLimit caps hits when the caller passes no positive limit.
const defaultSearchLimit = 50

// SearchOpts parameterizes Search. When neither SearchContent nor
// SearchFrontmatter is set, content search is assumed.
type SearchOpts struct {
	Query             string
	Limit             int
	SearchContent     bool
	SearchFrontmatter bool
	CaseSensitive     bool
	PathPrefix        string
	ExcludePaths      []string
}

// Hit is one search result, with descriptive keys.
type Hit struct {
	Path       string `json:"path"`
	Title      string `json:"title"`
	Excerpt    string `json:"excerpt"`
	MatchCount int    `json:"matchCount"`
	Line       int    `json:"line"` // 1-based line in the file of the first match
	URI        string `json:"uri"`
}

// Search walks the vault and returns hits whose searched text contains the
// query at least once, capped at the (defaulted) limit.
func (v *Vault) Search(opts SearchOpts) ([]Hit, error) {
	hits := []Hit{}
	if opts.Query == "" {
		return hits, nil
	}
	if !opts.SearchContent && !opts.SearchFrontmatter {
		opts.SearchContent = true
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	prefix := strings.Trim(filepath.ToSlash(opts.PathPrefix), "/")
	var excludes []string
	for _, e := range opts.ExcludePaths {
		if e = strings.Trim(filepath.ToSlash(e), "/"); e != "" {
			excludes = append(excludes, e)
		}
	}

	err := v.walkNotes(func(rel string, _ fs.DirEntry) error {
		if len(hits) >= limit {
			return filepath.SkipAll
		}
		if prefix != "" && !underPath(rel, prefix) {
			return nil
		}
		for _, e := range excludes {
			if underPath(rel, e) {
				return nil
			}
		}
		raw, rerr := os.ReadFile(filepath.Join(v.AbsPath, filepath.FromSlash(rel)))
		if rerr != nil {
			return nil
		}
		s := string(raw)
		_, body, hadFM, _ := splitFrontmatter(raw)
		bodyStart := len(s) - len(body)
		fmLineOffset := strings.Count(s[:bodyStart], "\n")

		total := 0
		firstLine := 0
		firstExcerpt := ""
		found := false
		consider := func(text string, lineBase int) {
			count, idx := locate(text, opts.Query, opts.CaseSensitive)
			if count == 0 {
				return
			}
			total += count
			if !found {
				found = true
				firstLine = lineBase + strings.Count(text[:idx], "\n") + 1
				firstExcerpt = makeExcerpt(text, idx, len(opts.Query))
			}
		}
		// Frontmatter first (it sits at the top of the file), then body.
		if opts.SearchFrontmatter && hadFM {
			consider(s[:bodyStart], 0)
		}
		if opts.SearchContent {
			consider(body, fmLineOffset)
		}
		if !found {
			return nil
		}
		hits = append(hits, Hit{
			Path:       rel,
			Title:      noteTitle(rel, body),
			Excerpt:    firstExcerpt,
			MatchCount: total,
			Line:       firstLine,
			URI:        v.obsidianURI(rel),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return hits, nil
}

// underPath reports whether rel is p itself or nested under p (slash paths).
func underPath(rel, p string) bool {
	return rel == p || strings.HasPrefix(rel, p+"/")
}

// locate returns the occurrence count of query in text and the byte index of the
// first occurrence (-1 when absent). Case-insensitive unless caseSensitive; the
// index is into the (lower-cased) search space, which equals the original for the
// ASCII text that dominates notes.
func locate(text, query string, caseSensitive bool) (count, firstIdx int) {
	hay, needle := text, query
	if !caseSensitive {
		hay, needle = strings.ToLower(text), strings.ToLower(query)
	}
	return strings.Count(hay, needle), strings.Index(hay, needle)
}

// makeExcerpt returns a one-line, length-bounded window of text around idx.
func makeExcerpt(text string, idx, qlen int) string {
	const pad = 60
	if idx < 0 {
		idx = 0
	}
	start := max(idx-pad, 0)
	end := min(idx+qlen+pad, len(text))
	return extutil.CleanOneLine(text[start:end], 200)
}

// noteTitle is the note's first `# ` heading, falling back to its filename
// without extension.
func noteTitle(rel, body string) string {
	for _, line := range strings.SplitN(body, "\n", 200) {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "# ") {
			return strings.TrimSpace(t[2:])
		}
	}
	base := path.Base(rel)
	return strings.TrimSuffix(base, path.Ext(base))
}
