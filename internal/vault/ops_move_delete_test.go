package vault

import (
	"os"
	"path/filepath"
	"testing"
)

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// --- move (§5/§6/§11) ------------------------------------------------------

func TestMoveFileSuccess(t *testing.T) {
	v, dir := testVault(t)
	mustWrite(t, filepath.Join(dir, "a.md"), "content")
	res, err := v.MoveFile("a.md", "sub/b.md", "a.md", "sub/b.md")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Success {
		t.Fatalf("res = %+v, want success", res)
	}
	if exists(filepath.Join(dir, "a.md")) {
		t.Error("source still exists after move")
	}
	if got := readFile(t, filepath.Join(dir, "sub", "b.md")); got != "content" {
		t.Errorf("moved content = %q, want %q", got, "content")
	}
}

func TestMoveConfirmationMismatchRefuses(t *testing.T) {
	v, dir := testVault(t)
	mustWrite(t, filepath.Join(dir, "a.md"), "content")

	// Wrong confirmNewPath -> refuse, nothing moved.
	res, err := v.MoveFile("a.md", "b.md", "a.md", "WRONG.md")
	if err != nil {
		t.Fatal(err)
	}
	if res.Success {
		t.Error("expected refusal on confirmation mismatch")
	}
	if !exists(filepath.Join(dir, "a.md")) {
		t.Error("source was moved despite confirmation mismatch")
	}
	if exists(filepath.Join(dir, "b.md")) {
		t.Error("destination created despite confirmation mismatch")
	}
}

func TestMoveRefusesExistingDestinationAndEscape(t *testing.T) {
	v, dir := testVault(t)
	mustWrite(t, filepath.Join(dir, "a.md"), "A")
	mustWrite(t, filepath.Join(dir, "b.md"), "B")

	// Destination exists -> hard error, no clobber.
	if _, err := v.MoveFile("a.md", "b.md", "a.md", "b.md"); err == nil {
		t.Error("expected error moving onto an existing destination")
	}
	if got := readFile(t, filepath.Join(dir, "b.md")); got != "B" {
		t.Errorf("destination clobbered: %q", got)
	}

	// Confinement: escaping newPath rejected (confirmations match the escape).
	if _, err := v.MoveFile("a.md", "../escape.md", "a.md", "../escape.md"); err == nil {
		t.Error("expected confinement error on escaping newPath")
	}
}

// --- delete (§5/§6/§11) ----------------------------------------------------

func TestDeleteNone(t *testing.T) {
	v, dir := testVault(t)
	mustWrite(t, filepath.Join(dir, "a.md"), "x")
	res, err := v.DeleteNote("a.md", "a.md", TrashNone)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Success || exists(filepath.Join(dir, "a.md")) {
		t.Errorf("res=%+v, file still present=%v", res, exists(filepath.Join(dir, "a.md")))
	}
}

func TestDeleteLocalPreservesSubdir(t *testing.T) {
	v, dir := testVault(t)
	mustWrite(t, filepath.Join(dir, "Notes", "a.md"), "x")
	res, err := v.DeleteNote("Notes/a.md", "Notes/a.md", TrashLocal)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Success {
		t.Fatalf("res = %+v", res)
	}
	if exists(filepath.Join(dir, "Notes", "a.md")) {
		t.Error("original still present after local trash")
	}
	trashed := filepath.Join(dir, trashDir, "Notes", "a.md")
	if got := readFile(t, trashed); got != "x" {
		t.Errorf("trashed copy = %q (subdir structure should be preserved)", got)
	}
}

func TestDeleteLocalCollisionSuffix(t *testing.T) {
	v, dir := testVault(t)
	mustWrite(t, filepath.Join(dir, "a.md"), "first")
	if _, err := v.DeleteNote("a.md", "a.md", TrashLocal); err != nil {
		t.Fatal(err)
	}
	// Recreate and delete again — must not clobber the first trashed copy.
	mustWrite(t, filepath.Join(dir, "a.md"), "second")
	if _, err := v.DeleteNote("a.md", "a.md", TrashLocal); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(dir, trashDir, "a.md")); got != "first" {
		t.Errorf("first trashed copy = %q, want 'first'", got)
	}
	if got := readFile(t, filepath.Join(dir, trashDir, "a-1.md")); got != "second" {
		t.Errorf("second trashed copy = %q, want 'second' at a-1.md", got)
	}
}

func TestDeleteConfirmationMismatchRefuses(t *testing.T) {
	v, dir := testVault(t)
	mustWrite(t, filepath.Join(dir, "a.md"), "x")
	res, err := v.DeleteNote("a.md", "WRONG.md", TrashNone)
	if err != nil {
		t.Fatal(err)
	}
	if res.Success {
		t.Error("expected refusal on confirmation mismatch")
	}
	if !exists(filepath.Join(dir, "a.md")) {
		t.Error("file deleted despite confirmation mismatch")
	}
}

func TestDeleteSystemUnsupported(t *testing.T) {
	v, dir := testVault(t)
	mustWrite(t, filepath.Join(dir, "a.md"), "x")
	if _, err := v.DeleteNote("a.md", "a.md", TrashSystem); err == nil {
		t.Error("expected 'system' trashMode to return a not-supported error")
	}
	if !exists(filepath.Join(dir, "a.md")) {
		t.Error("file removed even though system trash is unsupported")
	}
}

// Trashed notes must be invisible to search/stats (the walk excludes .trash/).
func TestTrashExcludedFromSearch(t *testing.T) {
	v, dir := testVault(t)
	mustWrite(t, filepath.Join(dir, "a.md"), "needle here")
	if _, err := v.DeleteNote("a.md", "a.md", TrashLocal); err != nil {
		t.Fatal(err)
	}
	hits, err := v.Search(SearchOpts{Query: "needle"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 0 {
		t.Errorf("search found trashed note: %+v", hits)
	}
}
