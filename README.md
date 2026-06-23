# terva-ext-obsidian

A native Go [terva](https://github.com/terva-sh/terva) extension that reads and
writes **Obsidian vaults** directly — a from-scratch reimplementation of the core
of [`@bitbonsai/mcpvault`](https://www.npmjs.com/package/@bitbonsai/mcpvault)
without the Node MCP server, and handling **multiple vaults from one process**: a
single shared tool set, each call scoped by a `vaultId`. The host registers it
under the name **`obsidian`**, so its tools surface namespaced under `obsidian`.

## Why native (not the MCP server)

- **Multi-vault.** mcpvault is one-vault-per-process; 8 vaults over MCP ≈ 120
  tools. This extension exposes ~19 tools total, each scoped by `vaultId`.
- **No Node.** A single Go binary on WSL reads Windows `/mnt/c/...` vault paths
  directly — no Node runtime, no per-vault server.
- **One consistent response envelope** by design — every tool returns
  `{vaultId, vaultName, path, data, message}` as JSON, with descriptive keys.
- **Safe by construction.** Every path is confined to its vault (no `..`,
  absolute, or symlink escapes); writes/moves/deletes are gated by the host and
  destructive ops require matching confirmation arguments.

## Install

```bash
terva ext install https://github.com/terva-sh/terva-ext-obsidian
```

`run.sh` builds the binary on first launch (and after any source change), so a Go
toolchain (1.22+) on `PATH` is all that's needed — no committed platform binary.

## Requirements

terva **v0.109.1+** and Go **1.22+**. `go.mod` pins `terva.sh/terva v0.109.1`
(the release with the host-config API this extension uses).

## Configure

Three layers, lowest→highest precedence: **file < host < env**.

- **Interactive (easiest):** terva's **`/extensions`** dialog — set `roots`,
  `defaultVaultId`, and the `explicitVaults` / `excludeVaults` globs; changes
  apply live (no restart, thanks to the host-config API).
- **File:** `$TERVA_HOME/ext-data/obsidian/config.json` (created with empty
  defaults on first run), the structured/advanced layer:

  ```json
  {
    "roots": ["/mnt/c/Users/<you>/Documents/Obsidian"],
    "vaults": [],
    "defaultVaultId": "personal"
  }
  ```

  Each immediate subdirectory of a `root` that contains a `.obsidian/` folder is
  a vault. `vaults` lists explicit out-of-root vault paths.

- **Env:** `TERVA_OBSIDIAN_ROOTS` (`:`-separated, replaces `roots`) and
  `TERVA_OBSIDIAN_EXCLUDE` (`:`-separated globs, appended hard-hide) — launch-time
  overrides.

### Excluding sensitive vaults

Two glob lists (matched against the vault id) keep sensitive vaults out of the
model's reach:

- **`excludeVaults`** — hidden entirely: not discovered, listed, or readable.
- **`explicitVaults`** — readable only by exact `vaultId` and excluded from the
  cross-vault `*_all_vaults` tools (so the agent must name them deliberately).

Example: `"explicitVaults": ["private*"]` keeps `private*` vaults out of
`search_all_vaults` but still reachable by id; launching with
`TERVA_OBSIDIAN_EXCLUDE=private*` hides them entirely for that run.

## Tools

Every vault-scoped tool takes a `vaultId` (falling back to `defaultVaultId` if
configured). Call `list_vaults` first to learn the ids.

**Read** (no approval prompt): `list_vaults`, `get_vault_stats`,
`list_directory`, `list_all_tags`, `get_notes_info`, `get_frontmatter`,
`read_note`, `read_multiple_notes`, `search_notes`.

**Write** (host prompts): `write_note` (overwrite/append/prepend), `patch_note`
(exact-string replace), `update_frontmatter` (merge/replace), `manage_tags`
(add/remove/list).

**Move / delete** (host prompts + confirmation args): `move_note`, `move_file`,
`delete_note` (trash modes: `local` → vault `.trash/`, `none` → permanent).

**Cross-vault aggregates** (read-only): `search_all_vaults`,
`get_all_vault_stats`, `list_all_vault_tags` — query across all non-explicit
vaults (or a named `vaultIds` set) in one call, grouped by vault.

**`/obsidian`** opens a vault-picker panel (set a session preferred default);
`/obsidian reload` rescans roots without a restart.

## Develop

```bash
just test     # go test -race ./internal/...   (no terva needed)
just lint     # go vet + gofmt check
just build    # build ./terva-ext-obsidian
just ci       # lint + race tests
```

The pure vault logic lives in `internal/vault` (no SDK import) and is unit-tested
against temp fixture vaults; `app.go` is the thin SDK glue.

## License

[MIT](LICENSE) © Drew Short.
