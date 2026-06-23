package vault

// Move/delete operations (IMPLEMENTATION-PLAN.md §5/§6, Phase 3). External
// mutations, so their tools declare AuthorityExternalMutate AND require the
// confirmation args: a confirmation mismatch is a soft success:false no-op that
// touches nothing (§7), NOT a hard error. Every path is confined via resolvePath.
//
// Moves do NOT rewrite inbound [[wikilinks]] — mcpvault parity (§12.3).

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// MoveResult is the result of move_note / move_file.
type MoveResult struct {
	Success bool   `json:"success"`
	OldPath string `json:"oldPath"`
	NewPath string `json:"newPath"`
	Message string `json:"message"`
}

// MoveFile moves a single file within the vault. Both confirmation args must
// equal their corresponding paths or the move is refused (soft success:false,
// nothing touched). It refuses to overwrite an existing destination and does not
// move directories. Inbound wikilinks are NOT rewritten.
func (v *Vault) MoveFile(oldPath, newPath, confirmOld, confirmNew string) (MoveResult, error) {
	if strings.TrimSpace(oldPath) != strings.TrimSpace(confirmOld) ||
		strings.TrimSpace(newPath) != strings.TrimSpace(confirmNew) {
		return MoveResult{Success: false, OldPath: cleanRel(oldPath), NewPath: cleanRel(newPath),
			Message: "confirmation mismatch: confirmOldPath/confirmNewPath must equal oldPath/newPath; nothing moved"}, nil
	}
	oldAbs, err := v.resolvePath(oldPath)
	if err != nil {
		return MoveResult{}, err
	}
	newAbs, err := v.resolvePath(newPath)
	if err != nil {
		return MoveResult{}, err
	}
	fi, err := os.Stat(oldAbs)
	if err != nil {
		return MoveResult{}, fmt.Errorf("move: source not found: %s", cleanRel(oldPath))
	}
	if fi.IsDir() {
		return MoveResult{}, fmt.Errorf("move: source is a directory, not a file: %s", cleanRel(oldPath))
	}
	if _, err := os.Stat(newAbs); err == nil {
		return MoveResult{}, fmt.Errorf("move: destination already exists: %s", cleanRel(newPath))
	}
	if err := os.MkdirAll(filepath.Dir(newAbs), 0o755); err != nil {
		return MoveResult{}, err
	}
	if err := moveFile(oldAbs, newAbs); err != nil {
		return MoveResult{}, err
	}
	return MoveResult{Success: true, OldPath: cleanRel(oldPath), NewPath: cleanRel(newPath),
		Message: fmt.Sprintf("moved %s -> %s", cleanRel(oldPath), cleanRel(newPath))}, nil
}

// TrashMode selects how delete_note disposes of a note.
type TrashMode string

const (
	TrashLocal  TrashMode = "local"  // move into the vault's .trash/ (recoverable)
	TrashNone   TrashMode = "none"   // permanent delete
	TrashSystem TrashMode = "system" // OS recycle bin — deferred on WSL→Windows
)

// DeleteResult is the result of delete_note.
type DeleteResult struct {
	Success bool   `json:"success"`
	Path    string `json:"path"`
	Message string `json:"message"`
}

// DeleteNote deletes a note. confirmPath must equal path or the delete is refused
// (soft success:false, nothing touched). trashMode defaults to local.
//   - local: move into the vault's .trash/, preserving the subdir structure
//     (collisions get a -N suffix so a re-delete never clobbers).
//   - none: permanent delete.
//   - system: OS trash — not supported yet on WSL→Windows (returns an error).
func (v *Vault) DeleteNote(path, confirmPath string, mode TrashMode) (DeleteResult, error) {
	if strings.TrimSpace(path) != strings.TrimSpace(confirmPath) {
		return DeleteResult{Success: false, Path: cleanRel(path),
			Message: "confirmation mismatch: confirmPath must equal path; nothing deleted"}, nil
	}
	if mode == "" {
		mode = TrashLocal
	}
	abs, err := v.resolvePath(path)
	if err != nil {
		return DeleteResult{}, err
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return DeleteResult{}, fmt.Errorf("delete: not found: %s", cleanRel(path))
	}
	if fi.IsDir() {
		return DeleteResult{}, fmt.Errorf("delete: path is a directory, not a note: %s", cleanRel(path))
	}

	switch mode {
	case TrashNone:
		if err := os.Remove(abs); err != nil {
			return DeleteResult{}, err
		}
		return DeleteResult{Success: true, Path: cleanRel(path), Message: "permanently deleted " + cleanRel(path)}, nil
	case TrashLocal:
		dest, err := v.trashDest(path)
		if err != nil {
			return DeleteResult{}, err
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return DeleteResult{}, err
		}
		if err := moveFile(abs, dest); err != nil {
			return DeleteResult{}, err
		}
		rel, _ := filepath.Rel(v.AbsPath, dest)
		return DeleteResult{Success: true, Path: cleanRel(path), Message: "moved to trash: " + filepath.ToSlash(rel)}, nil
	case TrashSystem:
		return DeleteResult{}, fmt.Errorf("delete: trashMode 'system' (OS recycle bin) is not supported yet on WSL→Windows; use 'local' or 'none'")
	default:
		return DeleteResult{}, fmt.Errorf("delete: unknown trashMode %q (want local|none|system)", mode)
	}
}

// trashDest returns the absolute .trash/ destination for a vault-relative note,
// mirroring its subdir structure, with a -N suffix when a trashed copy already
// exists so a re-delete never overwrites the earlier one.
func (v *Vault) trashDest(rel string) (string, error) {
	base := filepath.Join(v.AbsPath, trashDir, filepath.FromSlash(cleanRel(rel)))
	if _, err := os.Stat(base); os.IsNotExist(err) {
		return base, nil
	}
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for i := 1; i < 10000; i++ {
		cand := fmt.Sprintf("%s-%d%s", stem, i, ext)
		if _, err := os.Stat(cand); os.IsNotExist(err) {
			return cand, nil
		}
	}
	return "", fmt.Errorf("delete: too many trashed copies of %s", cleanRel(rel))
}

// moveFile renames src to dst, falling back to copy+remove for the rare
// cross-device case (some WSL/mount layouts). dst must not already exist.
func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	if err := copyFile(src, dst); err != nil {
		return err
	}
	return os.Remove(src)
}

// copyFile copies src to a freshly-created dst (O_EXCL — never clobbers),
// preserving the source's permission bits.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fi.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	return out.Close()
}
