// Command terva-ext-obsidian is a native terva extension that reads and writes
// Obsidian vaults — multiple vaults from one process, each operation scoped by a
// `vaultId` argument (a Go reimplementation of mcpvault's core; see
// IMPLEMENTATION-PLAN.md). The host registers it under the extension name
// "obsidian", so its tools surface namespaced under `obsidian`.
//
// SCAFFOLD STATE: this is the bare skeleton. The lifecycle is wired and the
// extension loads, but NO tools are registered yet — the pure vault core
// (internal/vault) and the tool handlers (app.go) are stubs marked TODO(core).
// Implement them per IMPLEMENTATION-PLAN.md, then register the tools in the block
// below.
package main

import (
	"fmt"
	"os"

	"terva-ext-obsidian/internal/version"

	"terva.sh/terva/packages/agent/ext"
)

func main() {
	// version.Version is pinned equal to extension.json's "version" by a test;
	// bump both together on release.
	e := ext.New("obsidian", version.Version)

	// Protocol-2 floor: context cards + headless session identity. The authority
	// taxonomy and the host-config API (Config/OnConfig) are part of the v0.109.1
	// author surface and work without raising this floor — old hosts that don't
	// honor the finer classes simply prompt, and never emit config_update, which
	// are the safe defaults.
	e.RequireProtocol(2)

	// Standing policy, folded into the cached system prompt. Keep tool
	// descriptions terse and mirror only the essentials there (a user/project can
	// opt out of context injection via disable_context_extensions).
	e.ContributeContext(contextPolicy)

	a := newApp(e)

	// Vaults are GLOBAL, not per-session — but the config lives in the writable
	// data dir, only reachable once the host handshake has populated Host().
	// OnSession is the first hook to fire with Host() populated (and is delivered
	// in headless modes too), so we use it solely to lazily build the vault set.
	// ensureLoaded is idempotent, so re-firing on resume/fork/new is harmless.
	// (IMPLEMENTATION-PLAN.md §4 — no other per-session state.)
	e.OnSession(func(ext.Session) { a.ensureLoaded(); a.updateStatus() })

	// Phase 4 UX (§8): a /obsidian vault-picker panel (set a session preferred
	// default), `/obsidian reload` to rescan roots without restarting, and a
	// status segment showing the vault count.
	e.Command("obsidian", "Obsidian vaults — pick a preferred vault; `/obsidian reload` rescans, `/obsidian clear` resets", a.handleCommand)
	e.OnPanelKey(panelID, a.handleKey, a.handleClose)

	// Host config (extension.json `config`, set via terva's /extensions dialog):
	// re-read and rediscover when the user changes a value, so a new root or
	// exclusion takes effect live without a restart (§3). loadConfig layers this
	// over the file config.json.
	e.OnConfig(func(ext.Config) {
		if _, err := a.reload(); err != nil {
			e.Logf("obsidian: config_update reload: %v", err)
		}
		a.updateStatus()
		a.renderPanelIfOpen()
	})

	// Phase 1 — the read surface (IMPLEMENTATION-PLAN.md §5/§10). Every read tool
	// declares ReadOnly AND AuthorityLocalRead: on a host that understands the
	// authority taxonomy the richer class wins (auto-allowed, no prompt); an older
	// host that only knows readOnlyHint still admits them. Both are honest here —
	// these tools only inspect the vault. (Phase 2/3 write/move/delete tools will
	// declare ext.AuthorityExternalMutate so the host prompts.)
	readOnly := []ext.ToolOption{ext.ReadOnly(), ext.WithAuthority(ext.AuthorityLocalRead)}
	e.Tool("list_vaults", descListVaults, schemaListVaults(), a.handleListVaults, readOnly...)
	e.Tool("get_vault_stats", descVaultStats, schemaVaultID(), a.handleVaultStats, readOnly...)
	e.Tool("list_directory", descListDir, schemaListDir(), a.handleListDirectory, readOnly...)
	e.Tool("list_all_tags", descAllTags, schemaVaultID(), a.handleAllTags, readOnly...)
	e.Tool("get_notes_info", descNotesInfo, schemaNotesInfo(), a.handleNotesInfo, readOnly...)
	e.Tool("get_frontmatter", descGetFM, schemaPath(), a.handleGetFrontmatter, readOnly...)
	e.Tool("read_note", descReadNote, schemaPath(), a.handleReadNote, readOnly...)
	e.Tool("read_multiple_notes", descReadMulti, schemaReadMulti(), a.handleReadMultiple, readOnly...)
	e.Tool("search_notes", descSearch, schemaSearch(), a.handleSearch, readOnly...)

	// Phase 2 — mutations (§5/§10.2). Vault paths live OUTSIDE the terva
	// workspace, so these declare ext.AuthorityExternalMutate: the host prompts
	// before the write lands in ask/workspace approval modes (the honest, safe
	// class). They take no confirmation args — confirmation is for Phase 3
	// move/delete.
	mutate := []ext.ToolOption{ext.WithAuthority(ext.AuthorityExternalMutate)}
	e.Tool("write_note", descWrite, schemaWrite(), a.handleWriteNote, mutate...)
	e.Tool("patch_note", descPatch, schemaPatch(), a.handlePatchNote, mutate...)
	e.Tool("update_frontmatter", descUpdateFM, schemaUpdateFM(), a.handleUpdateFrontmatter, mutate...)
	e.Tool("manage_tags", descManageTags, schemaManageTags(), a.handleManageTags, mutate...)

	// Phase 3 — move/delete (§5/§10.3). Same external-mutation authority, and the
	// ops additionally REQUIRE matching confirmation args (a mismatch is a soft
	// no-op that touches nothing — the host prompt is not the only gate).
	e.Tool("move_note", descMoveNote, schemaMove(), a.handleMoveNote, mutate...)
	e.Tool("move_file", descMoveFile, schemaMove(), a.handleMoveFile, mutate...)
	e.Tool("delete_note", descDelete, schemaDelete(), a.handleDeleteNote, mutate...)

	// Phase 4 — cross-vault aggregates (§5). Read-only; they default to every
	// non-explicitOnly vault so a sensitive vault (config `explicitVaults`) is only
	// touched when named in vaultIds.
	e.Tool("search_all_vaults", descSearchAll, schemaSearchAll(), a.handleSearchAll, readOnly...)
	e.Tool("get_all_vault_stats", descStatsAll, schemaVaultIDs(), a.handleStatsAll, readOnly...)
	e.Tool("list_all_vault_tags", descTagsAll, schemaVaultIDs(), a.handleTagsAll, readOnly...)

	if err := e.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// contextPolicy is the standing guidance the model sees each turn (§4). Keep it
// terse; the per-tool specifics live in each tool's description.
const contextPolicy = "An `obsidian` extension exposes tools to read and write " +
	"local Obsidian vaults. Call `list_vaults` first to learn the available " +
	"vault ids. Every vault-scoped tool takes a `vaultId` (it falls back to the " +
	"configured default only if one is set). Write tools (write_note, patch_note, " +
	"update_frontmatter, manage_tags) change files on disk and the host will " +
	"prompt to approve them; update_frontmatter with merge:false and write_note " +
	"with mode:overwrite replace existing data, so prefer merge/append/prepend " +
	"unless you mean to replace. move_note/move_file and delete_note require " +
	"confirmation arguments that must equal their paths exactly (confirmOldPath/" +
	"confirmNewPath, confirmPath) — a mismatch refuses and changes nothing, so " +
	"echo the path back exactly, never guess. delete_note defaults to recoverable " +
	".trash; pass trashMode:none only when a permanent delete is intended."
