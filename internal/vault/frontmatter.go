package vault

// YAML frontmatter handling (IMPLEMENTATION-PLAN.md §4). Obsidian frontmatter is
// a leading `---\n…\n---\n` block. Split/join are ROUND-TRIP SAFE in the sense
// that matters: the note BODY is preserved byte-for-byte, and an empty
// frontmatter map emits no block at all. Re-emitted YAML keys are sorted (the
// yaml.v3 map encoding) — deterministic, not original-order, which is acceptable
// churn for a map-based API; the body is never touched.

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// splitFrontmatter separates a leading `---` YAML block from the note body. It
// returns the parsed frontmatter (an empty, non-nil map when there is none),
// the remaining body verbatim, whether a block was present, and a parse error.
//
// A block is recognized only when the file's very first line is exactly `---`
// (trailing CR/spaces tolerated) AND a later line is exactly `---`. A leading
// `---` with no closing delimiter is treated as ordinary content (hadFM=false),
// so a horizontal rule at the top of a note can't be mistaken for frontmatter
// and silently swallowed. CRLF endings are handled.
func splitFrontmatter(raw []byte) (fm map[string]any, body string, hadFM bool, err error) {
	s := string(raw)

	ok, afterOpen := delimiterLine(s, 0)
	if !ok {
		return map[string]any{}, s, false, nil
	}

	// Scan line by line for the closing delimiter.
	for i := afterOpen; i < len(s); {
		if closed, afterClose := delimiterLine(s, i); closed {
			yamlText := s[afterOpen:i]
			body = s[afterClose:]
			fm = map[string]any{}
			if strings.TrimSpace(yamlText) != "" {
				if uerr := yaml.Unmarshal([]byte(yamlText), &fm); uerr != nil {
					return nil, "", true, fmt.Errorf("frontmatter: parse: %w", uerr)
				}
				if fm == nil { // e.g. YAML "null"
					fm = map[string]any{}
				}
			}
			return fm, body, true, nil
		}
		nl := strings.IndexByte(s[i:], '\n')
		if nl < 0 {
			break
		}
		i += nl + 1
	}

	// Opening delimiter but no closing one: not frontmatter, leave content intact.
	return map[string]any{}, s, false, nil
}

// delimiterLine reports whether the line beginning at index i is a frontmatter
// delimiter (exactly `---`, tolerating a trailing CR and trailing spaces/tabs),
// and returns the index just past that line's newline.
func delimiterLine(s string, i int) (bool, int) {
	end := len(s)
	if nl := strings.IndexByte(s[i:], '\n'); nl >= 0 {
		end = i + nl
	}
	line := strings.TrimRight(s[i:end], " \t\r")
	if line != "---" {
		return false, 0
	}
	after := end
	if after < len(s) && s[after] == '\n' {
		after++
	}
	return true, after
}

// joinFrontmatter re-emits a note from frontmatter + body. An empty map writes
// no block at all (just the body); otherwise it writes `---\n<yaml>---\n` then
// the body. yaml.Marshal terminates its output with a newline.
func joinFrontmatter(fm map[string]any, body string) ([]byte, error) {
	if len(fm) == 0 {
		return []byte(body), nil
	}
	y, err := yaml.Marshal(fm)
	if err != nil {
		return nil, fmt.Errorf("frontmatter: marshal: %w", err)
	}
	var b strings.Builder
	b.WriteString("---\n")
	b.Write(y)
	b.WriteString("---\n")
	b.WriteString(body)
	return []byte(b.String()), nil
}
