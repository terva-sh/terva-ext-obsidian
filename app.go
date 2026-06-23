package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"

	"terva-ext-obsidian/internal/config"
	"terva-ext-obsidian/internal/extutil"
	"terva-ext-obsidian/internal/vault"

	"terva.sh/terva/packages/agent/ext"
)

const (
	panelID  = "obsidian-vaults" // interactive vault-picker panel id
	statusID = "obsidian"        // status-segment id
)

// app is the thin SDK glue over the pure internal/vault core: it loads config,
// holds the discovered vault set, and (once implemented) parses tool args, calls
// the vault ops, and wraps results in the §7 envelope. No business logic lives
// here — that all belongs in internal/vault.
type app struct {
	e *ext.Extension

	mu      sync.Mutex
	loaded  bool
	cfg     config.Config
	set     *vault.VaultSet
	loadErr error
	// preferredVaultID is a session-scoped default chosen via the /obsidian panel;
	// it takes precedence over the configured defaultVaultId when a tool omits
	// vaultId. Empty until the user picks one.
	preferredVaultID string
	panelOpen        bool
}

func newApp(e *ext.Extension) *app { return &app{e: e} }

// ensureLoaded builds the vault set once, from the writable config in the
// extension's data dir (DataFS layers it over shipped defaults). Idempotent and
// safe to call from every OnSession and at the top of every handler.
func (a *app) ensureLoaded() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.loaded {
		return
	}
	a.loaded = true

	cfg, err := a.loadConfig()
	if err != nil {
		a.loadErr = err
		a.e.Logf("obsidian: config load: %v", err)
		return
	}
	a.cfg = cfg

	set, err := vault.Discover(cfg)
	if err != nil {
		a.loadErr = err
		a.e.Logf("obsidian: vault discovery: %v", err)
		return
	}
	a.set = set
}

// loadConfig builds the effective config by layering, lowest precedence first:
// the on-disk config.json (config.Load), then terva's host-supplied config
// (extension.json `config`, via ApplyHost), then the env overrides (ApplyEnv).
// So an interactive /extensions change beats the file, and a launch-time env var
// beats both. SDK-only reads here (Host()/Config()), no a.* state, so it is safe
// to call with or without a.mu held.
func (a *app) loadConfig() (config.Config, error) {
	cfg, err := config.Load(a.e.Host().DataFS())
	if err != nil {
		return cfg, err
	}
	hc := a.e.Config()
	config.ApplyHost(&cfg, config.HostValues{
		Roots:          hc.String(config.KeyRoots),
		DefaultVaultID: hc.String(config.KeyDefaultVaultID),
		ExcludeVaults:  hc.String(config.KeyExcludeVaults),
		ExplicitVaults: hc.String(config.KeyExplicitVaults),
	})
	config.ApplyEnv(&cfg, os.Getenv(config.EnvRoots), os.Getenv(config.EnvExclude))
	return cfg, nil
}

// envelope is the single consistent response shape every tool returns as JSON
// text (IMPLEMENTATION-PLAN.md §7): vaultId/vaultName carry vault identity,
// `data` holds the structured payload, `message` is human-readable. Soft no-op
// outcomes (patch not-found, confirmation mismatch) set success:false inside
// `data` and still return through here; hard failures use ext.TextErrorResult.
type envelope struct {
	VaultID   string `json:"vaultId,omitempty"`
	VaultName string `json:"vaultName,omitempty"`
	Path      string `json:"path,omitempty"`
	Data      any    `json:"data,omitempty"`
	Message   string `json:"message,omitempty"`
}

// result marshals an envelope into a tool result.
func result(env envelope) ext.ToolResult {
	b, err := json.Marshal(env)
	if err != nil {
		return ext.TextErrorResult("obsidian: marshal result: " + err.Error())
	}
	return ext.TextResult(string(b))
}

// ---------------------------------------------------------------------------
// Handlers — TODO(core): one per tool (§5). Each follows: parse args → resolve
// the vault (a.set.Resolve) → call the internal/vault op → wrap in `result`.
//
// handleListVaults below is a REFERENCE handler showing the flow end-to-end. It
// is intentionally NOT registered in main.go yet (Discover is still a stub);
// wire it up — and write the rest — as the core lands.
// ---------------------------------------------------------------------------

// resolveVault is the shared front half of every vault-scoped handler: ensure
// the vault set is loaded, surface a config/load failure as an error result, and
// resolve the id (empty falls back to the configured default). On failure it
// returns ok=false and the error result the handler should return verbatim.
func (a *app) resolveVault(id string) (*vault.Vault, ext.ToolResult, bool) {
	set, errRes, ok := a.currentSet()
	if !ok {
		return nil, errRes, false
	}
	if id == "" {
		// Session preferred (from the /obsidian panel) wins over the config default.
		a.mu.Lock()
		id = a.preferredVaultID
		a.mu.Unlock()
	}
	v, err := set.Resolve(id)
	if err != nil {
		return nil, ext.TextErrorResult(err.Error()), false
	}
	return v, ext.ToolResult{}, true
}

// currentSet returns the live vault set under lock (it may be swapped by an
// /obsidian reload while tool handlers run in their own goroutines), or an error
// result when config/discovery failed.
func (a *app) currentSet() (*vault.VaultSet, ext.ToolResult, bool) {
	a.ensureLoaded()
	a.mu.Lock()
	loadErr, set := a.loadErr, a.set
	a.mu.Unlock()
	if loadErr != nil {
		return nil, ext.TextErrorResult("obsidian not configured: " + loadErr.Error()), false
	}
	if set == nil {
		return nil, ext.TextErrorResult("obsidian: no vaults loaded"), false
	}
	return set, ext.ToolResult{}, true
}

// handleListVaults backs `list_vaults`: no vaultId, lists every discovered vault
// plus the configured default. Read-only (ext.ReadOnly()).
func (a *app) handleListVaults(_ json.RawMessage) ext.ToolResult {
	set, errRes, ok := a.currentSet()
	if !ok {
		return errRes
	}
	type row struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		Root         string `json:"root"`
		Path         string `json:"path"`
		ExplicitOnly bool   `json:"explicitOnly,omitempty"`
	}
	rows := make([]row, 0)
	for _, v := range set.List() {
		rows = append(rows, row{ID: v.ID, Name: v.Name, Root: v.Root, Path: v.AbsPath, ExplicitOnly: v.ExplicitOnly})
	}
	return result(envelope{Data: map[string]any{
		"vaults":         rows,
		"defaultVaultId": set.DefaultID(),
	}})
}

// handleVaultStats backs `get_vault_stats`.
func (a *app) handleVaultStats(raw json.RawMessage) ext.ToolResult {
	var in struct {
		VaultID string `json:"vaultId"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return ext.TextErrorResult("invalid args: " + err.Error())
	}
	v, errRes, ok := a.resolveVault(in.VaultID)
	if !ok {
		return errRes
	}
	stats, err := v.Stats()
	if err != nil {
		return ext.TextErrorResult(err.Error())
	}
	return result(envelope{VaultID: v.ID, VaultName: v.Name, Data: stats})
}

// handleListDirectory backs `list_directory`.
func (a *app) handleListDirectory(raw json.RawMessage) ext.ToolResult {
	var in struct {
		VaultID string `json:"vaultId"`
		Path    string `json:"path"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return ext.TextErrorResult("invalid args: " + err.Error())
	}
	v, errRes, ok := a.resolveVault(in.VaultID)
	if !ok {
		return errRes
	}
	listing, err := v.ListDirectory(in.Path)
	if err != nil {
		return ext.TextErrorResult(err.Error())
	}
	return result(envelope{VaultID: v.ID, VaultName: v.Name, Path: in.Path, Data: listing})
}

// handleAllTags backs `list_all_tags`.
func (a *app) handleAllTags(raw json.RawMessage) ext.ToolResult {
	var in struct {
		VaultID string `json:"vaultId"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return ext.TextErrorResult("invalid args: " + err.Error())
	}
	v, errRes, ok := a.resolveVault(in.VaultID)
	if !ok {
		return errRes
	}
	tags, err := v.AllTags()
	if err != nil {
		return ext.TextErrorResult(err.Error())
	}
	return result(envelope{VaultID: v.ID, VaultName: v.Name, Data: tags})
}

// handleNotesInfo backs `get_notes_info`.
func (a *app) handleNotesInfo(raw json.RawMessage) ext.ToolResult {
	var in struct {
		VaultID string   `json:"vaultId"`
		Paths   []string `json:"paths"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return ext.TextErrorResult("invalid args: " + err.Error())
	}
	v, errRes, ok := a.resolveVault(in.VaultID)
	if !ok {
		return errRes
	}
	info, err := v.NotesInfo(in.Paths)
	if err != nil {
		return ext.TextErrorResult(err.Error())
	}
	return result(envelope{VaultID: v.ID, VaultName: v.Name, Data: info})
}

// handleGetFrontmatter backs `get_frontmatter`.
func (a *app) handleGetFrontmatter(raw json.RawMessage) ext.ToolResult {
	var in struct {
		VaultID string `json:"vaultId"`
		Path    string `json:"path"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return ext.TextErrorResult("invalid args: " + err.Error())
	}
	v, errRes, ok := a.resolveVault(in.VaultID)
	if !ok {
		return errRes
	}
	fm, err := v.Frontmatter(in.Path)
	if err != nil {
		return ext.TextErrorResult(err.Error())
	}
	return result(envelope{VaultID: v.ID, VaultName: v.Name, Path: in.Path, Data: fm})
}

// handleReadNote backs `read_note`.
func (a *app) handleReadNote(raw json.RawMessage) ext.ToolResult {
	var in struct {
		VaultID string `json:"vaultId"`
		Path    string `json:"path"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return ext.TextErrorResult("invalid args: " + err.Error())
	}
	v, errRes, ok := a.resolveVault(in.VaultID)
	if !ok {
		return errRes
	}
	note, err := v.ReadNote(in.Path)
	if err != nil {
		return ext.TextErrorResult(err.Error())
	}
	return result(envelope{VaultID: v.ID, VaultName: v.Name, Path: in.Path, Data: note})
}

// handleReadMultiple backs `read_multiple_notes`. When the caller selects
// neither field, both content and frontmatter are returned.
func (a *app) handleReadMultiple(raw json.RawMessage) ext.ToolResult {
	var in struct {
		VaultID            string   `json:"vaultId"`
		Paths              []string `json:"paths"`
		IncludeContent     bool     `json:"includeContent"`
		IncludeFrontmatter bool     `json:"includeFrontmatter"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return ext.TextErrorResult("invalid args: " + err.Error())
	}
	v, errRes, ok := a.resolveVault(in.VaultID)
	if !ok {
		return errRes
	}
	if !in.IncludeContent && !in.IncludeFrontmatter {
		in.IncludeContent, in.IncludeFrontmatter = true, true
	}
	res := v.ReadMultiple(in.Paths, in.IncludeContent, in.IncludeFrontmatter)
	return result(envelope{VaultID: v.ID, VaultName: v.Name, Data: res})
}

// handleSearch backs `search_notes`.
func (a *app) handleSearch(raw json.RawMessage) ext.ToolResult {
	var in struct {
		VaultID           string   `json:"vaultId"`
		Query             string   `json:"query"`
		Limit             int      `json:"limit"`
		SearchContent     bool     `json:"searchContent"`
		SearchFrontmatter bool     `json:"searchFrontmatter"`
		CaseSensitive     bool     `json:"caseSensitive"`
		PathPrefix        string   `json:"pathPrefix"`
		ExcludePaths      []string `json:"excludePaths"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return ext.TextErrorResult("invalid args: " + err.Error())
	}
	v, errRes, ok := a.resolveVault(in.VaultID)
	if !ok {
		return errRes
	}
	hits, err := v.Search(vault.SearchOpts{
		Query:             in.Query,
		Limit:             in.Limit,
		SearchContent:     in.SearchContent,
		SearchFrontmatter: in.SearchFrontmatter,
		CaseSensitive:     in.CaseSensitive,
		PathPrefix:        in.PathPrefix,
		ExcludePaths:      in.ExcludePaths,
	})
	if err != nil {
		return ext.TextErrorResult(err.Error())
	}
	return result(envelope{VaultID: v.ID, VaultName: v.Name, Data: hits})
}

// ---------------------------------------------------------------------------
// Mutation handlers (Phase 2, §5/§6). Each declares AuthorityExternalMutate at
// registration so the host prompts before the write lands.
// ---------------------------------------------------------------------------

// handleWriteNote backs `write_note`.
func (a *app) handleWriteNote(raw json.RawMessage) ext.ToolResult {
	var in struct {
		VaultID     string         `json:"vaultId"`
		Path        string         `json:"path"`
		Content     string         `json:"content"`
		Frontmatter map[string]any `json:"frontmatter"`
		Mode        string         `json:"mode"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return ext.TextErrorResult("invalid args: " + err.Error())
	}
	v, errRes, ok := a.resolveVault(in.VaultID)
	if !ok {
		return errRes
	}
	res, err := v.WriteNote(in.Path, in.Content, in.Frontmatter, vault.WriteMode(in.Mode))
	if err != nil {
		return ext.TextErrorResult(err.Error())
	}
	return result(envelope{VaultID: v.ID, VaultName: v.Name, Path: res.Path, Data: res})
}

// handlePatchNote backs `patch_note`.
func (a *app) handlePatchNote(raw json.RawMessage) ext.ToolResult {
	var in struct {
		VaultID    string `json:"vaultId"`
		Path       string `json:"path"`
		Find       string `json:"find"`
		Replace    string `json:"replace"`
		ReplaceAll bool   `json:"replaceAll"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return ext.TextErrorResult("invalid args: " + err.Error())
	}
	v, errRes, ok := a.resolveVault(in.VaultID)
	if !ok {
		return errRes
	}
	res, err := v.PatchNote(in.Path, in.Find, in.Replace, in.ReplaceAll)
	if err != nil {
		return ext.TextErrorResult(err.Error())
	}
	return result(envelope{VaultID: v.ID, VaultName: v.Name, Path: res.Path, Data: res})
}

// handleUpdateFrontmatter backs `update_frontmatter`. `merge` defaults to true;
// only an explicit merge:false triggers the destructive whole-object replace.
func (a *app) handleUpdateFrontmatter(raw json.RawMessage) ext.ToolResult {
	var in struct {
		VaultID string         `json:"vaultId"`
		Path    string         `json:"path"`
		Fields  map[string]any `json:"fields"`
		Merge   *bool          `json:"merge"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return ext.TextErrorResult("invalid args: " + err.Error())
	}
	v, errRes, ok := a.resolveVault(in.VaultID)
	if !ok {
		return errRes
	}
	merge := in.Merge == nil || *in.Merge
	res, err := v.UpdateFrontmatter(in.Path, in.Fields, merge)
	if err != nil {
		return ext.TextErrorResult(err.Error())
	}
	return result(envelope{VaultID: v.ID, VaultName: v.Name, Path: res.Path, Data: res})
}

// handleManageTags backs `manage_tags`.
func (a *app) handleManageTags(raw json.RawMessage) ext.ToolResult {
	var in struct {
		VaultID string   `json:"vaultId"`
		Path    string   `json:"path"`
		Action  string   `json:"action"`
		Tags    []string `json:"tags"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return ext.TextErrorResult("invalid args: " + err.Error())
	}
	v, errRes, ok := a.resolveVault(in.VaultID)
	if !ok {
		return errRes
	}
	res, err := v.ManageTags(in.Path, in.Action, in.Tags)
	if err != nil {
		return ext.TextErrorResult(err.Error())
	}
	return result(envelope{VaultID: v.ID, VaultName: v.Name, Path: res.Path, Data: res})
}

// ---------------------------------------------------------------------------
// Move/delete handlers (Phase 3, §5/§6). AuthorityExternalMutate + matching
// confirmation args; a confirmation mismatch returns success:false (soft no-op).
// ---------------------------------------------------------------------------

// moveArgs is shared by move_note and move_file (identical surface).
type moveArgs struct {
	VaultID        string `json:"vaultId"`
	OldPath        string `json:"oldPath"`
	NewPath        string `json:"newPath"`
	ConfirmOldPath string `json:"confirmOldPath"`
	ConfirmNewPath string `json:"confirmNewPath"`
}

// move backs both move_note and move_file — same confined, confirmed file move.
func (a *app) move(raw json.RawMessage) ext.ToolResult {
	var in moveArgs
	if err := json.Unmarshal(raw, &in); err != nil {
		return ext.TextErrorResult("invalid args: " + err.Error())
	}
	v, errRes, ok := a.resolveVault(in.VaultID)
	if !ok {
		return errRes
	}
	res, err := v.MoveFile(in.OldPath, in.NewPath, in.ConfirmOldPath, in.ConfirmNewPath)
	if err != nil {
		return ext.TextErrorResult(err.Error())
	}
	return result(envelope{VaultID: v.ID, VaultName: v.Name, Path: res.NewPath, Data: res})
}

func (a *app) handleMoveNote(raw json.RawMessage) ext.ToolResult { return a.move(raw) }
func (a *app) handleMoveFile(raw json.RawMessage) ext.ToolResult { return a.move(raw) }

// handleDeleteNote backs `delete_note`.
func (a *app) handleDeleteNote(raw json.RawMessage) ext.ToolResult {
	var in struct {
		VaultID     string `json:"vaultId"`
		Path        string `json:"path"`
		ConfirmPath string `json:"confirmPath"`
		TrashMode   string `json:"trashMode"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return ext.TextErrorResult("invalid args: " + err.Error())
	}
	v, errRes, ok := a.resolveVault(in.VaultID)
	if !ok {
		return errRes
	}
	res, err := v.DeleteNote(in.Path, in.ConfirmPath, vault.TrashMode(in.TrashMode))
	if err != nil {
		return ext.TextErrorResult(err.Error())
	}
	return result(envelope{VaultID: v.ID, VaultName: v.Name, Path: res.Path, Data: res})
}

// ---------------------------------------------------------------------------
// Cross-vault aggregate handlers (Phase 4, §5). Read-only. An empty vaultIds
// targets every non-explicit-only vault; a given list is honored verbatim.
// ---------------------------------------------------------------------------

// handleSearchAll backs `search_all_vaults`.
func (a *app) handleSearchAll(raw json.RawMessage) ext.ToolResult {
	var in struct {
		Query             string   `json:"query"`
		Limit             int      `json:"limit"`
		SearchContent     bool     `json:"searchContent"`
		SearchFrontmatter bool     `json:"searchFrontmatter"`
		CaseSensitive     bool     `json:"caseSensitive"`
		PathPrefix        string   `json:"pathPrefix"`
		ExcludePaths      []string `json:"excludePaths"`
		VaultIDs          []string `json:"vaultIds"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return ext.TextErrorResult("invalid args: " + err.Error())
	}
	set, errRes, ok := a.currentSet()
	if !ok {
		return errRes
	}
	groups, err := set.SearchAll(vault.SearchOpts{
		Query:             in.Query,
		Limit:             in.Limit,
		SearchContent:     in.SearchContent,
		SearchFrontmatter: in.SearchFrontmatter,
		CaseSensitive:     in.CaseSensitive,
		PathPrefix:        in.PathPrefix,
		ExcludePaths:      in.ExcludePaths,
	}, in.VaultIDs)
	if err != nil {
		return ext.TextErrorResult(err.Error())
	}
	return result(envelope{Data: groups})
}

// handleStatsAll backs `get_all_vault_stats`.
func (a *app) handleStatsAll(raw json.RawMessage) ext.ToolResult {
	var in struct {
		VaultIDs []string `json:"vaultIds"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return ext.TextErrorResult("invalid args: " + err.Error())
	}
	set, errRes, ok := a.currentSet()
	if !ok {
		return errRes
	}
	groups, err := set.StatsAll(in.VaultIDs)
	if err != nil {
		return ext.TextErrorResult(err.Error())
	}
	return result(envelope{Data: groups})
}

// handleTagsAll backs `list_all_vault_tags`.
func (a *app) handleTagsAll(raw json.RawMessage) ext.ToolResult {
	var in struct {
		VaultIDs []string `json:"vaultIds"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return ext.TextErrorResult("invalid args: " + err.Error())
	}
	set, errRes, ok := a.currentSet()
	if !ok {
		return errRes
	}
	groups, err := set.TagsAll(in.VaultIDs)
	if err != nil {
		return ext.TextErrorResult(err.Error())
	}
	return result(envelope{Data: groups})
}

// ---------------------------------------------------------------------------
// /obsidian command, vault-picker panel, reload, and status (Phase 4, §8).
// ---------------------------------------------------------------------------

// handleCommand backs the /obsidian slash command:
//
//	/obsidian          open the vault-picker panel
//	/obsidian reload   rescan roots (vault set changes otherwise need a restart)
//	/obsidian clear    clear the session preferred-default vault
func (a *app) handleCommand(args string) ext.Response {
	switch strings.TrimSpace(strings.ToLower(args)) {
	case "reload":
		n, err := a.reload()
		if err != nil {
			return ext.Errorf("obsidian reload: %v", err)
		}
		a.updateStatus()
		a.renderPanelIfOpen()
		return ext.Display(fmt.Sprintf("obsidian: reloaded — %s", vaultCount(n)))
	case "clear":
		a.mu.Lock()
		a.preferredVaultID = ""
		a.mu.Unlock()
		a.renderPanelIfOpen()
		return ext.Display("obsidian: cleared the session preferred vault")
	default:
		a.mu.Lock()
		a.panelOpen = true
		a.mu.Unlock()
		title, lines, footer := a.panelContent()
		return ext.OpenPanel(panelID, title, lines, footer)
	}
}

// handleKey handles vault-picker panel keys: digits set the preferred vault by
// row, c clears it, r reloads.
func (a *app) handleKey(key, text string) {
	if key != "rune" {
		return
	}
	switch {
	case len(text) == 1 && text[0] >= '1' && text[0] <= '9':
		a.selectPreferredByIndex(int(text[0]-'0') - 1)
	case strings.EqualFold(text, "c"):
		a.mu.Lock()
		a.preferredVaultID = ""
		a.mu.Unlock()
	case strings.EqualFold(text, "r"):
		if _, err := a.reload(); err == nil {
			a.updateStatus()
		}
	}
	a.renderPanelIfOpen()
}

// handleClose marks the panel closed.
func (a *app) handleClose() {
	a.mu.Lock()
	a.panelOpen = false
	a.mu.Unlock()
}

// selectPreferredByIndex sets the session preferred vault to the i-th listed one.
func (a *app) selectPreferredByIndex(i int) {
	set, _, ok := a.currentSet()
	if !ok {
		return
	}
	vs := set.List()
	if i < 0 || i >= len(vs) {
		return
	}
	a.mu.Lock()
	a.preferredVaultID = vs[i].ID
	a.mu.Unlock()
}

// reload re-reads config and rediscovers vaults, swapping the live set. A
// preferred vault that no longer exists is cleared. Returns the new vault count.
func (a *app) reload() (int, error) {
	cfg, err := a.loadConfig()
	if err != nil {
		return 0, err
	}
	set, err := vault.Discover(cfg)
	if err != nil {
		return 0, err
	}
	a.mu.Lock()
	a.cfg, a.set, a.loadErr, a.loaded = cfg, set, nil, true
	if a.preferredVaultID != "" {
		if _, err := set.Resolve(a.preferredVaultID); err != nil {
			a.preferredVaultID = ""
		}
	}
	a.mu.Unlock()
	return len(set.List()), nil
}

// panelContent renders the vault list with markers: › preferred, [explicit] for
// explicit-only vaults, (default) for the configured default.
func (a *app) panelContent() (title string, lines []string, footer string) {
	title = "Obsidian vaults"
	set, _, ok := a.currentSet()
	if !ok {
		return title, []string{"(obsidian not configured — set roots in config.json)"}, "r reload · q close"
	}
	a.mu.Lock()
	preferred := a.preferredVaultID
	a.mu.Unlock()
	vs := set.List()
	if len(vs) == 0 {
		return title, []string{"(no vaults found under the configured roots)"}, "r reload · q close"
	}
	lines = make([]string, 0, len(vs))
	for i, v := range vs {
		marker := "  "
		if v.ID == preferred {
			marker = "› "
		}
		suffix := ""
		if v.ID == set.DefaultID() {
			suffix += "  (default)"
		}
		if v.ExplicitOnly {
			suffix += "  [explicit]"
		}
		name := extutil.CleanOneLine(v.Name, 50)
		lines = append(lines, fmt.Sprintf("%s%d. %s — %s%s", marker, i+1, v.ID, name, suffix))
	}
	return title, lines, "1-9 set preferred · c clear · r reload · q close"
}

// renderPanelIfOpen re-renders the panel when it's open.
func (a *app) renderPanelIfOpen() {
	a.mu.Lock()
	open := a.panelOpen
	a.mu.Unlock()
	if !open {
		return
	}
	title, lines, footer := a.panelContent()
	a.e.RenderPanel(panelID, title, lines, footer)
}

// updateStatus refreshes the status segment with the vault count.
func (a *app) updateStatus() {
	set, _, ok := a.currentSet()
	if !ok {
		a.e.SetStatus(statusID, "")
		return
	}
	a.e.SetStatus(statusID, "obsidian: "+vaultCount(len(set.List())))
}

// vaultCount formats a count with correct pluralization.
func vaultCount(n int) string {
	if n == 1 {
		return "1 vault"
	}
	return fmt.Sprintf("%d vaults", n)
}
