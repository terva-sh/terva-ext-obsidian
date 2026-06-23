package vault

import (
	"os"
	"path/filepath"
	"testing"

	"terva-ext-obsidian/internal/config"
)

// --- fixtures --------------------------------------------------------------

func mustMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func mustWrite(t *testing.T, file, content string) {
	t.Helper()
	mustMkdir(t, filepath.Dir(file))
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// mkVault creates parent/name with a .obsidian/ marker and returns its path.
func mkVault(t *testing.T, parent, name string) string {
	t.Helper()
	dir := filepath.Join(parent, name)
	mustMkdir(t, filepath.Join(dir, obsidianDir))
	return dir
}

// --- path confinement (§6/§11) ---------------------------------------------

func TestResolvePathConfinement(t *testing.T) {
	dir := t.TempDir()
	v := &Vault{ID: "t", Name: "Test", AbsPath: dir}
	mustWrite(t, filepath.Join(dir, "note.md"), "hi")
	mustWrite(t, filepath.Join(dir, "sub", "deep.md"), "hi")

	for _, ok := range []string{"note.md", "sub/deep.md", "", ".", "sub"} {
		if _, err := v.resolvePath(ok); err != nil {
			t.Errorf("resolvePath(%q) unexpected error: %v", ok, err)
		}
	}
	for _, bad := range []string{"../outside.md", "../../etc/passwd", "sub/../../escape.md", "/etc/passwd"} {
		if _, err := v.resolvePath(bad); err == nil {
			t.Errorf("resolvePath(%q) = nil, want rejection", bad)
		}
	}

	// A symlink pointing outside the vault must not become a back door.
	outside := t.TempDir()
	mustWrite(t, filepath.Join(outside, "secret.md"), "top secret")
	if err := os.Symlink(outside, filepath.Join(dir, "escape")); err != nil {
		t.Skipf("symlinks unsupported here: %v", err)
	}
	if _, err := v.resolvePath("escape/secret.md"); err == nil {
		t.Error("resolvePath through an escaping symlink = nil, want rejection")
	}
}

// --- discovery + disambiguation (§3.2/§11) ---------------------------------

func TestDiscoverDisambiguation(t *testing.T) {
	base := t.TempDir()
	rootA := filepath.Join(base, "Obsidian")
	rootB := filepath.Join(base, "Vaults")
	mkVault(t, rootA, "Personal")
	mkVault(t, rootA, "R18 - Misc")
	mkVault(t, rootB, "Personal") // collides with rootA/Personal
	mkVault(t, rootB, "Work")
	// A non-vault dir under a root must be ignored.
	mustMkdir(t, filepath.Join(rootA, "NotAVault"))

	set, err := Discover(config.Config{Roots: []string{rootA, rootB}})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, v := range set.List() {
		if ids[v.ID] {
			t.Errorf("duplicate id %q", v.ID)
		}
		ids[v.ID] = true
	}
	for _, want := range []string{"r18_misc", "work", "obsidian_personal", "vaults_personal"} {
		if !ids[want] {
			t.Errorf("missing expected id %q; got %v", want, ids)
		}
	}
	if ids["personal"] {
		t.Error("collision not disambiguated: bare 'personal' present")
	}
	if ids["notavault"] {
		t.Error("non-vault directory was discovered as a vault")
	}
}

func TestDiscoverEmpty(t *testing.T) {
	set, err := Discover(config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if got := len(set.List()); got != 0 {
		t.Errorf("empty config: got %d vaults, want 0", got)
	}
}

// --- frontmatter split (§4/§11) --------------------------------------------

func TestSplitFrontmatter(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		wantFM   bool
		wantBody string
	}{
		{"none", "Just content\n", false, "Just content\n"},
		{"normal", "---\ntitle: Hello\n---\n\nBody\n", true, "\nBody\n"},
		{"empty-block", "---\n---\nBody", true, "Body"},
		{"body-has-rule", "---\ntitle: x\n---\nA\n---\nB\n", true, "A\n---\nB\n"},
		{"crlf", "---\r\ntitle: y\r\n---\r\nBody\r\n", true, "Body\r\n"},
		{"open-no-close", "---\nA\nB\n", false, "---\nA\nB\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fm, body, hadFM, err := splitFrontmatter([]byte(c.raw))
			if err != nil {
				t.Fatalf("error: %v", err)
			}
			if hadFM != c.wantFM {
				t.Errorf("hadFM = %v, want %v", hadFM, c.wantFM)
			}
			if body != c.wantBody {
				t.Errorf("body = %q, want %q", body, c.wantBody)
			}
			if fm == nil {
				t.Error("fm is nil; want non-nil map")
			}
		})
	}
}

func TestFrontmatterRoundTrip(t *testing.T) {
	raw := []byte("---\ncount: 3\ntitle: Hello\n---\nBody text\nLine 2\n")
	fm, body, hadFM, err := splitFrontmatter(raw)
	if err != nil || !hadFM {
		t.Fatalf("split: err=%v hadFM=%v", err, hadFM)
	}
	if body != "Body text\nLine 2\n" {
		t.Fatalf("body = %q", body)
	}
	out, err := joinFrontmatter(fm, body)
	if err != nil {
		t.Fatal(err)
	}
	fm2, body2, _, err := splitFrontmatter(out)
	if err != nil {
		t.Fatal(err)
	}
	if body2 != body {
		t.Errorf("round-trip body = %q, want %q", body2, body)
	}
	if fm2["title"] != "Hello" || fm2["count"] != 3 {
		t.Errorf("round-trip fm = %v", fm2)
	}
}

// --- read ops (§5/§11) -----------------------------------------------------

func TestReadNote(t *testing.T) {
	dir := t.TempDir()
	v := &Vault{ID: "t", Name: "Test", AbsPath: dir}
	mustWrite(t, filepath.Join(dir, "n.md"), "---\ntitle: T\n---\nHello\n")
	n, err := v.ReadNote("n.md")
	if err != nil {
		t.Fatal(err)
	}
	if n.Content != "Hello\n" {
		t.Errorf("content = %q, want %q", n.Content, "Hello\n")
	}
	if n.Frontmatter["title"] != "T" {
		t.Errorf("frontmatter = %v", n.Frontmatter)
	}
}

func TestReadMultipleMix(t *testing.T) {
	dir := t.TempDir()
	v := &Vault{ID: "t", Name: "Test", AbsPath: dir}
	mustWrite(t, filepath.Join(dir, "ok.md"), "content")
	res := v.ReadMultiple([]string{"ok.md", "missing.md", "../escape.md"}, true, true)
	if len(res.OK) != 1 || res.OK[0].Path != "ok.md" {
		t.Errorf("OK = %+v, want one entry 'ok.md'", res.OK)
	}
	if len(res.Err) != 2 {
		t.Errorf("Err = %+v, want 2 entries", res.Err)
	}
}

func TestListDirectoryAndStats(t *testing.T) {
	dir := t.TempDir()
	mustMkdir(t, filepath.Join(dir, obsidianDir))
	v := &Vault{ID: "t", Name: "Test", AbsPath: dir}
	mustWrite(t, filepath.Join(dir, "a.md"), "x")
	mustWrite(t, filepath.Join(dir, "b.md"), "yy")
	mustWrite(t, filepath.Join(dir, "sub", "c.md"), "zzz")

	listing, err := v.ListDirectory("")
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Files) != 2 || listing.Files[0] != "a.md" || listing.Files[1] != "b.md" {
		t.Errorf("files = %v, want [a.md b.md]", listing.Files)
	}
	if len(listing.Dirs) != 1 || listing.Dirs[0] != "sub" {
		t.Errorf("dirs = %v, want [sub] (.obsidian hidden)", listing.Dirs)
	}

	st, err := v.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if st.Notes != 3 {
		t.Errorf("notes = %d, want 3", st.Notes)
	}
	if st.Folders != 1 {
		t.Errorf("folders = %d, want 1 (.obsidian excluded)", st.Folders)
	}
	if len(st.Recent) != 3 {
		t.Errorf("recent = %d, want 3", len(st.Recent))
	}
}

func TestAllTagsAndNotesInfo(t *testing.T) {
	dir := t.TempDir()
	mustMkdir(t, filepath.Join(dir, obsidianDir))
	v := &Vault{ID: "t", Name: "Test", AbsPath: dir}
	mustWrite(t, filepath.Join(dir, "a.md"), "---\ntags:\n  - foo\n  - bar\n---\nbody\n")
	mustWrite(t, filepath.Join(dir, "b.md"), "---\ntags: foo, baz\n---\nbody\n")

	tags := mustTags(t, v)
	// foo appears in both -> highest count, first.
	if len(tags) == 0 || tags[0].Tag != "foo" || tags[0].Count != 2 {
		t.Errorf("tags = %+v, want foo:2 first", tags)
	}

	info, err := v.NotesInfo([]string{"a.md", "nope.md"})
	if err != nil {
		t.Fatal(err)
	}
	if len(info) != 1 || info[0].Path != "a.md" || !info[0].HasFrontmatter {
		t.Errorf("notesInfo = %+v, want one entry a.md with frontmatter", info)
	}
}

func TestObsidianURI(t *testing.T) {
	v := &Vault{ID: "t", Name: "My Vault", AbsPath: "/x"}
	got := v.obsidianURI("Folder/Note.md")
	want := "obsidian://open?vault=My%20Vault&file=Folder%2FNote"
	if got != want {
		t.Errorf("obsidianURI = %q, want %q", got, want)
	}
}

// --- search (§5/§11) -------------------------------------------------------

func TestSearch(t *testing.T) {
	dir := t.TempDir()
	mustMkdir(t, filepath.Join(dir, obsidianDir))
	v := &Vault{ID: "t", Name: "Test", AbsPath: dir}
	mustWrite(t, filepath.Join(dir, "a.md"), "---\ntags:\n  - foo\n---\n# Title A\napple apple banana\n")
	mustWrite(t, filepath.Join(dir, "sub", "b.md"), "banana split\n")
	mustWrite(t, filepath.Join(dir, trashDir, "c.md"), "apple\n") // excluded from walks

	// Content search: exact occurrence count; .trash excluded; title from heading.
	hits := mustSearch(t, v, SearchOpts{Query: "apple"})
	if len(hits) != 1 || hits[0].Path != "a.md" {
		t.Fatalf("apple hits = %+v, want one a.md", hits)
	}
	if hits[0].MatchCount != 2 {
		t.Errorf("matchCount = %d, want 2", hits[0].MatchCount)
	}
	if hits[0].Title != "Title A" {
		t.Errorf("title = %q, want %q", hits[0].Title, "Title A")
	}
	if hits[0].Line != 6 {
		t.Errorf("line = %d, want 6", hits[0].Line)
	}

	// Frontmatter-only search.
	hits = mustSearch(t, v, SearchOpts{Query: "foo", SearchFrontmatter: true})
	if len(hits) != 1 || hits[0].Path != "a.md" {
		t.Errorf("frontmatter hits = %+v, want one a.md", hits)
	}

	// pathPrefix restricts; excludePaths skips.
	hits = mustSearch(t, v, SearchOpts{Query: "banana", PathPrefix: "sub"})
	if len(hits) != 1 || hits[0].Path != "sub/b.md" {
		t.Errorf("pathPrefix hits = %+v, want one sub/b.md", hits)
	}
	hits = mustSearch(t, v, SearchOpts{Query: "banana", ExcludePaths: []string{"sub"}})
	if len(hits) != 1 || hits[0].Path != "a.md" {
		t.Errorf("excludePaths hits = %+v, want one a.md", hits)
	}

	// Case sensitivity.
	if hits := mustSearch(t, v, SearchOpts{Query: "APPLE", CaseSensitive: true}); len(hits) != 0 {
		t.Errorf("case-sensitive APPLE hits = %+v, want none", hits)
	}
}

func mustSearch(t *testing.T, v *Vault, opts SearchOpts) []Hit {
	t.Helper()
	hits, err := v.Search(opts)
	if err != nil {
		t.Fatalf("search %+v: %v", opts, err)
	}
	return hits
}

func mustTags(t *testing.T, v *Vault) []TagCount {
	t.Helper()
	tags, err := v.AllTags()
	if err != nil {
		t.Fatalf("AllTags: %v", err)
	}
	return tags
}
