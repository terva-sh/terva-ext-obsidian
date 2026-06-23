package vault

import (
	"os"
	"path/filepath"
	"testing"
)

// testVault makes a temp vault with a .obsidian/ marker and returns a *Vault.
func testVault(t *testing.T) (*Vault, string) {
	t.Helper()
	dir := t.TempDir()
	mustMkdir(t, filepath.Join(dir, obsidianDir))
	return &Vault{ID: "t", Name: "Test", AbsPath: dir}, dir
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// --- write_note (§5/§11) ---------------------------------------------------

func TestWriteNoteOverwrite(t *testing.T) {
	v, dir := testVault(t)
	if _, err := v.WriteNote("n.md", "Hello", map[string]any{"title": "X"}, ModeOverwrite); err != nil {
		t.Fatal(err)
	}
	n, err := v.ReadNote("n.md")
	if err != nil {
		t.Fatal(err)
	}
	if n.Content != "Hello" || n.Frontmatter["title"] != "X" {
		t.Errorf("got content=%q fm=%v", n.Content, n.Frontmatter)
	}
	_ = dir
}

func TestWriteNoteAppendPreservesFrontmatter(t *testing.T) {
	v, dir := testVault(t)
	mustWrite(t, filepath.Join(dir, "n.md"), "---\ntitle: T\n---\nOriginal\n")
	if _, err := v.WriteNote("n.md", "MORE", nil, ModeAppend); err != nil {
		t.Fatal(err)
	}
	n, _ := v.ReadNote("n.md")
	if n.Frontmatter["title"] != "T" {
		t.Errorf("append dropped frontmatter: %v", n.Frontmatter)
	}
	if n.Content != "Original\nMORE\n" {
		t.Errorf("append body = %q, want %q", n.Content, "Original\nMORE\n")
	}
}

func TestWriteNotePrependLandsAfterFrontmatter(t *testing.T) {
	v, dir := testVault(t)
	mustWrite(t, filepath.Join(dir, "n.md"), "---\ntitle: T\n---\nOriginal\n")
	if _, err := v.WriteNote("n.md", "TOP", nil, ModePrepend); err != nil {
		t.Fatal(err)
	}
	raw := readFile(t, filepath.Join(dir, "n.md"))
	// The frontmatter block must still come first; TOP must be after it.
	closeIdx := indexAfterFrontmatter(raw)
	topIdx := indexOf(raw, "TOP")
	if closeIdx < 0 || topIdx < closeIdx {
		t.Fatalf("prepend landed inside/before frontmatter:\n%q", raw)
	}
	n, _ := v.ReadNote("n.md")
	if n.Frontmatter["title"] != "T" || n.Content != "TOP\nOriginal\n" {
		t.Errorf("got fm=%v content=%q", n.Frontmatter, n.Content)
	}
}

func TestWriteNoteAppendCreatesMissing(t *testing.T) {
	v, _ := testVault(t)
	if _, err := v.WriteNote("new/fresh.md", "Body", map[string]any{"a": "b"}, ModeAppend); err != nil {
		t.Fatal(err)
	}
	n, err := v.ReadNote("new/fresh.md")
	if err != nil {
		t.Fatal(err)
	}
	if n.Frontmatter["a"] != "b" || n.Content != "Body\n" {
		t.Errorf("got fm=%v content=%q", n.Frontmatter, n.Content)
	}
}

// --- patch_note (§5/§6/§11) ------------------------------------------------

func TestPatchNote(t *testing.T) {
	v, dir := testVault(t)
	p := filepath.Join(dir, "p.md")
	mustWrite(t, p, "foo bar foo baz foo")

	// First-only replace; matchCount is the total occurrences.
	res, err := v.PatchNote("p.md", "foo", "X", false)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Success || res.MatchCount != 3 {
		t.Errorf("res = %+v, want success matchCount=3", res)
	}
	if got := readFile(t, p); got != "X bar foo baz foo" {
		t.Errorf("file = %q, want %q", got, "X bar foo baz foo")
	}

	// Not-found: file UNCHANGED, success=false, matchCount=0.
	before := readFile(t, p)
	res, err = v.PatchNote("p.md", "qux", "Y", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Success || res.MatchCount != 0 {
		t.Errorf("not-found res = %+v, want success=false matchCount=0", res)
	}
	if got := readFile(t, p); got != before {
		t.Errorf("not-found modified the file: %q", got)
	}

	// replaceAll.
	mustWrite(t, p, "aa aa aa")
	res, _ = v.PatchNote("p.md", "aa", "b", true)
	if res.MatchCount != 3 {
		t.Errorf("replaceAll matchCount = %d, want 3", res.MatchCount)
	}
	if got := readFile(t, p); got != "b b b" {
		t.Errorf("replaceAll file = %q, want %q", got, "b b b")
	}
}

// --- update_frontmatter (§5/§11) -------------------------------------------

func TestUpdateFrontmatterMerge(t *testing.T) {
	v, dir := testVault(t)
	mustWrite(t, filepath.Join(dir, "f.md"), "---\na: 1\nb: 2\n---\nbody\n")
	if _, err := v.UpdateFrontmatter("f.md", map[string]any{"b": 3, "c": 4}, true); err != nil {
		t.Fatal(err)
	}
	n, _ := v.ReadNote("f.md")
	if n.Frontmatter["a"] != 1 || n.Frontmatter["b"] != 3 || n.Frontmatter["c"] != 4 {
		t.Errorf("merge fm = %v, want a=1 b=3 c=4", n.Frontmatter)
	}
	if n.Content != "body\n" {
		t.Errorf("merge clobbered body: %q", n.Content)
	}
}

func TestUpdateFrontmatterReplaceAndNilDelete(t *testing.T) {
	v, dir := testVault(t)

	// merge=false replaces the whole object.
	mustWrite(t, filepath.Join(dir, "r.md"), "---\na: 1\nb: 2\n---\nx\n")
	if _, err := v.UpdateFrontmatter("r.md", map[string]any{"only": true}, false); err != nil {
		t.Fatal(err)
	}
	n, _ := v.ReadNote("r.md")
	if _, hasA := n.Frontmatter["a"]; hasA || n.Frontmatter["only"] != true {
		t.Errorf("replace fm = %v, want {only:true} only", n.Frontmatter)
	}

	// merge with a nil value deletes that key.
	mustWrite(t, filepath.Join(dir, "d.md"), "---\nx: 1\ny: 2\n---\nz\n")
	if _, err := v.UpdateFrontmatter("d.md", map[string]any{"x": nil}, true); err != nil {
		t.Fatal(err)
	}
	n, _ = v.ReadNote("d.md")
	if _, hasX := n.Frontmatter["x"]; hasX || n.Frontmatter["y"] != 2 {
		t.Errorf("nil-delete fm = %v, want {y:2}", n.Frontmatter)
	}
}

// --- manage_tags (§5/§11) --------------------------------------------------

func TestManageTags(t *testing.T) {
	v, dir := testVault(t)
	mustWrite(t, filepath.Join(dir, "t.md"), "---\ntags:\n  - keep\n  - drop\n---\nbody\n")

	res, err := v.ManageTags("t.md", "remove", []string{"drop"})
	if err != nil {
		t.Fatal(err)
	}
	if !eqStrings(res.CurrentTags, []string{"keep"}) {
		t.Errorf("after remove currentTags = %v, want [keep]", res.CurrentTags)
	}

	res, _ = v.ManageTags("t.md", "add", []string{"#new", "keep"}) // '#' stripped, dup ignored
	if !eqStrings(res.CurrentTags, []string{"keep", "new"}) {
		t.Errorf("after add currentTags = %v, want [keep new]", res.CurrentTags)
	}

	res, _ = v.ManageTags("t.md", "list", nil)
	if !eqStrings(res.CurrentTags, []string{"keep", "new"}) {
		t.Errorf("list currentTags = %v, want [keep new]", res.CurrentTags)
	}
	// list must not alter the body.
	if n, _ := v.ReadNote("t.md"); n.Content != "body\n" {
		t.Errorf("manage_tags clobbered body: %q", n.Content)
	}
}

// --- helpers ---------------------------------------------------------------

func eqStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// indexAfterFrontmatter returns the index just past the closing `---\n` of a
// leading frontmatter block, or -1 if there isn't one.
func indexAfterFrontmatter(s string) int {
	if len(s) < 4 || s[:4] != "---\n" {
		return -1
	}
	rest := s[4:]
	i := indexOf(rest, "\n---\n")
	if i < 0 {
		return -1
	}
	return 4 + i + len("\n---\n")
}
