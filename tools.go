package main

import "encoding/json"

// Tool descriptions and JSON-Schemas for the Phase-1 read surface
// (IMPLEMENTATION-PLAN.md §5). Descriptions stay terse — the standing policy
// lives in contextPolicy (main.go) — but each carries the essentials so the tool
// is usable if context injection is disabled. Every vault-scoped tool documents
// that `vaultId` falls back to the configured default when omitted.

// --- schema builders -------------------------------------------------------

// obj builds an object schema; required names are marked required.
func obj(props map[string]any, required ...string) json.RawMessage {
	m := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		m["required"] = required
	}
	b, _ := json.Marshal(m)
	return b
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}
func boolProp(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}
func intProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}
func strArr(desc string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
}

const vaultIDDesc = "Vault id (from list_vaults). Optional only if a defaultVaultId is configured."

func vaultIDProp() map[string]any { return strProp(vaultIDDesc) }

// --- list_vaults -----------------------------------------------------------

const descListVaults = "List every configured Obsidian vault (id, name, root, path) and the default vault id. " +
	"Call this first — every other tool needs a vaultId. A vault marked explicitOnly:true is excluded from the " +
	"*_all_vaults aggregates and must be named explicitly by id to read or search."

func schemaListVaults() json.RawMessage { return obj(map[string]any{}) }

// --- get_vault_stats -------------------------------------------------------

const descVaultStats = "Vault summary: note count, folder count, total note size, and recently-modified notes."

func schemaVaultID() json.RawMessage {
	return obj(map[string]any{"vaultId": vaultIDProp()})
}

// --- list_directory --------------------------------------------------------

const descListDir = "List one directory level in a vault. `path` is vault-relative ('' or omitted = vault root); " +
	"returns child dirs and files as vault-relative paths."

func schemaListDir() json.RawMessage {
	return obj(map[string]any{
		"vaultId": vaultIDProp(),
		"path":    strProp("Vault-relative directory ('' = root)."),
	})
}

// --- list_all_tags ---------------------------------------------------------

const descAllTags = "All frontmatter tags across the vault with per-tag note counts, most frequent first."

// (schema: just vaultId — schemaVaultID)

// --- get_notes_info --------------------------------------------------------

const descNotesInfo = "Metadata for the given notes: size, modified time, whether it has frontmatter, and an obsidian:// URI. " +
	"Missing paths are omitted from the result."

func schemaNotesInfo() json.RawMessage {
	return obj(map[string]any{
		"vaultId": vaultIDProp(),
		"paths":   strArr("Vault-relative note paths."),
	}, "paths")
}

// --- get_frontmatter -------------------------------------------------------

const descGetFM = "The parsed YAML frontmatter of a note ({} when it has none)."

// --- read_note -------------------------------------------------------------

const descReadNote = "Read a note: returns {frontmatter, content} with the YAML block stripped from content."

func schemaPath() json.RawMessage {
	return obj(map[string]any{
		"vaultId": vaultIDProp(),
		"path":    strProp("Vault-relative note path."),
	}, "path")
}

// --- read_multiple_notes ---------------------------------------------------

const descReadMulti = "Read several notes at once, partitioning successes from failures into {ok, err}. " +
	"includeContent/includeFrontmatter select fields (both default true)."

func schemaReadMulti() json.RawMessage {
	return obj(map[string]any{
		"vaultId":            vaultIDProp(),
		"paths":              strArr("Vault-relative note paths."),
		"includeContent":     boolProp("Include note body (default true)."),
		"includeFrontmatter": boolProp("Include parsed frontmatter (default true)."),
	}, "paths")
}

// --- search_notes ----------------------------------------------------------

const descSearch = "Search notes for an exact substring. Returns {path,title,excerpt,matchCount,line,uri} per hit. " +
	"matchCount is the exact occurrence count. Defaults to content search; set searchFrontmatter to include YAML."

func schemaSearch() json.RawMessage {
	return obj(map[string]any{
		"vaultId":           vaultIDProp(),
		"query":             strProp("Substring to find."),
		"limit":             intProp("Max hits (default 50)."),
		"searchContent":     boolProp("Search note bodies (default true when neither flag is set)."),
		"searchFrontmatter": boolProp("Search the YAML frontmatter block."),
		"caseSensitive":     boolProp("Case-sensitive match (default false)."),
		"pathPrefix":        strProp("Restrict to notes under this vault-relative path."),
		"excludePaths":      strArr("Vault-relative paths/prefixes to skip."),
	}, "query")
}

// === Phase 2: mutations (AuthorityExternalMutate) ==========================

func objProp(desc string) map[string]any {
	return map[string]any{"type": "object", "description": desc}
}

// --- write_note ------------------------------------------------------------

const descWrite = "Write a note. mode=overwrite replaces the file with frontmatter+content; " +
	"append adds to the body keeping frontmatter; prepend inserts content right after the frontmatter block. " +
	"Optional `frontmatter` (object) is merged in (or set, on overwrite). Creates the note and parent dirs if absent."

func schemaWrite() json.RawMessage {
	return obj(map[string]any{
		"vaultId":     vaultIDProp(),
		"path":        strProp("Vault-relative note path."),
		"content":     strProp("Note body text to write."),
		"frontmatter": objProp("YAML frontmatter fields (object)."),
		"mode": map[string]any{
			"type": "string", "enum": []string{"overwrite", "append", "prepend"},
			"description": "How to combine with any existing note (default overwrite).",
		},
	}, "path")
}

// --- patch_note ------------------------------------------------------------

const descPatch = "Exact-string replace in a note. matchCount is the occurrence count of `find`. " +
	"If `find` is not present the file is left untouched and success is false. replaceAll replaces every occurrence (else the first)."

func schemaPatch() json.RawMessage {
	return obj(map[string]any{
		"vaultId":    vaultIDProp(),
		"path":       strProp("Vault-relative note path."),
		"find":       strProp("Exact substring to replace."),
		"replace":    strProp("Replacement text."),
		"replaceAll": boolProp("Replace every occurrence (default false = first only)."),
	}, "path", "find", "replace")
}

// --- update_frontmatter ----------------------------------------------------

const descUpdateFM = "Edit a note's YAML frontmatter, preserving the body. merge=true (default) adds/overwrites keys " +
	"(a null value deletes that key); merge=false REPLACES the entire frontmatter object (destructive)."

func schemaUpdateFM() json.RawMessage {
	return obj(map[string]any{
		"vaultId": vaultIDProp(),
		"path":    strProp("Vault-relative note path."),
		"fields":  objProp("Frontmatter keys to set (null value deletes a key in merge mode)."),
		"merge":   boolProp("Merge into existing frontmatter (default true). false replaces everything."),
	}, "path", "fields")
}

// --- manage_tags -----------------------------------------------------------

const descManageTags = "Manage a note's frontmatter `tags`. action=add unions, remove subtracts, list is read-only. " +
	"Returns the resulting tag set as currentTags."

func schemaManageTags() json.RawMessage {
	return obj(map[string]any{
		"vaultId": vaultIDProp(),
		"path":    strProp("Vault-relative note path."),
		"action": map[string]any{
			"type": "string", "enum": []string{"add", "remove", "list"},
			"description": "add | remove | list.",
		},
		"tags": strArr("Tags to add or remove (leading '#' optional)."),
	}, "path", "action")
}

// === Phase 3: move / delete (AuthorityExternalMutate, confirmation-gated) ===

// --- move_note / move_file -------------------------------------------------

const descMoveNote = "Move/rename a note. Requires confirmOldPath==oldPath AND confirmNewPath==newPath " +
	"(mismatch refuses, moves nothing). Won't overwrite an existing destination. Does NOT rewrite inbound [[wikilinks]]."
const descMoveFile = "Move/rename any file in the vault (attachments, images, etc.). Same confirmation rules as move_note: " +
	"confirmOldPath==oldPath AND confirmNewPath==newPath, and it won't overwrite an existing destination."

func schemaMove() json.RawMessage {
	return obj(map[string]any{
		"vaultId":        vaultIDProp(),
		"oldPath":        strProp("Current vault-relative path."),
		"newPath":        strProp("Destination vault-relative path."),
		"confirmOldPath": strProp("Must equal oldPath exactly (safety confirmation)."),
		"confirmNewPath": strProp("Must equal newPath exactly (safety confirmation)."),
	}, "oldPath", "newPath", "confirmOldPath", "confirmNewPath")
}

// --- delete_note -----------------------------------------------------------

const descDelete = "Delete a note. Requires confirmPath==path (mismatch refuses, deletes nothing). " +
	"trashMode: local (default) moves it to the vault .trash/ recoverably; none deletes permanently; " +
	"system (OS recycle bin) is not supported yet on WSL→Windows."

func schemaDelete() json.RawMessage {
	return obj(map[string]any{
		"vaultId":     vaultIDProp(),
		"path":        strProp("Vault-relative note path."),
		"confirmPath": strProp("Must equal path exactly (safety confirmation)."),
		"trashMode": map[string]any{
			"type": "string", "enum": []string{"local", "none", "system"},
			"description": "local (default, recoverable) | none (permanent) | system (unsupported on WSL).",
		},
	}, "path", "confirmPath")
}

// === Phase 4: cross-vault aggregates (read-only) ===========================

const vaultIDsDesc = "Vaults to target by id. Omit/empty = every vault except explicitOnly ones; " +
	"name an explicitOnly vault here to include it deliberately."

const descSearchAll = "Search across multiple vaults in one call. Same args as search_notes plus vaultIds. " +
	"Returns results grouped by vault. Explicit-only vaults are skipped unless named in vaultIds."

func schemaSearchAll() json.RawMessage {
	return obj(map[string]any{
		"query":             strProp("Substring to find."),
		"limit":             intProp("Max hits PER vault (default 50)."),
		"searchContent":     boolProp("Search note bodies (default true when neither flag is set)."),
		"searchFrontmatter": boolProp("Search the YAML frontmatter block."),
		"caseSensitive":     boolProp("Case-sensitive match (default false)."),
		"pathPrefix":        strProp("Restrict to notes under this vault-relative path."),
		"excludePaths":      strArr("Vault-relative paths/prefixes to skip."),
		"vaultIds":          strArr(vaultIDsDesc),
	}, "query")
}

const descStatsAll = "Vault stats across multiple vaults (notes/folders/size/recent), grouped by vault. " +
	"Explicit-only vaults are skipped unless named in vaultIds."

const descTagsAll = "Frontmatter tag counts across multiple vaults, grouped by vault. " +
	"Explicit-only vaults are skipped unless named in vaultIds."

func schemaVaultIDs() json.RawMessage {
	return obj(map[string]any{"vaultIds": strArr(vaultIDsDesc)})
}
