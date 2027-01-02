# Crux
[![Build](https://github.com/example-git/crux/actions/workflows/build.yml/badge.svg)](https://github.com/example-git/crux/actions/workflows/build.yml)<img width="109" height="20" alt="badge" src="https://github.com/user-attachments/assets/66347d7f-6679-4bba-81b1-cf2da8ef63f7" href="https://deepwiki.com/example-git/crux"/>

Crux is a terminal-first agentic coding harness and an independently maintained derivative of [Charmbracelet's Crush](https://github.com/charmbracelet/crush).

It provides interactive terminal, web, and desktop clients, repository and LSP tools, MCP support, hooks, skills, custom subagents, authenticated remote workspaces, and a declarative provider plugin system.

> Crux is not affiliated with, sponsored by, endorsed by, or maintained by Charmbracelet, Inc.

## Demo

<strong><ins>The Codex, Claude.ai, and Gemini providers shown in this demo are not included with this software and must be created manually. The repository owner will not provide these plugins or a guide for creating or configuring them.</ins></strong>

![Crux demonstration using privately configured provider plugins](docs/assets/crux-demo.gif)

## Quick start

Build and install from source using the Go version in [`go.mod`](go.mod):

```sh
git clone https://github.com/example-git/crux.git
cd crux
./build.sh --install
```

Run Crux:

```sh
crux                                  # Interactive TUI
crux run "Explain the current changes" # Non-interactive run
crux --continue                       # Resume most recent session
crux -s SESSION_ID                    # Resume a specific session
crux web                              # Local web client (127.0.0.1:0)
```

Common commands: `crux models`, `crux login`, `crux accounts`, `crux session list`, `crux plugins list`, `crux connect`, `crux logs`, `crux export`, `crux import`.

## Updates

GitHub release binaries include the web client. Linux (x86-64 and ARM64) and macOS ARM64 also include the embedded mitmproxy runtime.

```sh
crux update --check       # Report the latest stable release without downloading it
crux update               # Verify and install when this command exits
crux update --auto=true   # Enable startup checks and automatic installation
crux update --auto=false  # Disable both; manual checks remain available
```

Stable release builds check once at terminal or web host startup by default. **Automatic downloads and installation are off by default.** In **Global Settings → General**, leave **Auto-check for Updates** on and **Auto-update** off to review each release before downloading. Development builds and prereleases use separate preferences with both switches off by default. The TUI command palette also offers manual check and install actions.

The terminal and web clients share these preferences and display scrollable Markdown release notes. In the web client, use **Check for updates** in General preferences for a manual check. Installation happens when the local Crux host exits, not when a browser tab closes. **Ignore until next update** cancels installation of that version and suppresses automatic offers until a newer release appears. Manual checks still show ignored releases. Closing the dialog leaves any verified update scheduled for exit. Compatibility aliases never check or offer updates.

Crux selects the current OS and architecture, verifies the archive against the release's SHA-256 `checksums.txt`, and replaces only the running executable at its matching `PATH` location on normal exit. Symlinks are preserved. The install directory must be writable. Use only a trusted release repository: both the archive and checksum come from it.

GitHub builds follow the publishing repository. To select a different public fork, export `CRUX_UPDATE_REPO=owner/repo` before starting Crux, or set `-ldflags="-X github.com/example-git/crux/internal/version.UpdateRepository=owner/repo"` at build time. The exported variable takes precedence; workspace `.env` files cannot select the update source.

## How Crux differs from Crush

Crux started as a fork of Charmbracelet's Crush, but has diverged into a different design and trust model:

- **User-controlled local execution:** Crux leaves local command choices to the user instead of imposing opaque local command blocks or extra permission tiers, and focuses its hard boundaries where trust actually crosses machines or plugins.
- **Declarative, non-executable plugins:** Provider, preset, and image-provider bundles are data-only JSON manifests validated offline with exact SHA-256 digest trust—never downloaded Bash scripts executed at startup.
- **Authenticated remote workspaces:** Remote servers use TLS 1.3 mTLS pairing, client-owned runtime authority (no silent fallback to server-side config/credentials), live revocation, and a server-to-client LLM relay.
- **Multi-account & power-user workflows:** Built-in multi-account OAuth namespaces with crash-safe journals, a local web/desktop client (`crux web`), custom `.md` subagent archetypes with worktrees and JS/CLI orchestration, standalone HNSW semantic indexing (`codebase_search`), durable project plans, auto-memory, path/image privacy masking, image generation, encrypted backups, and optional CLI compatibility adapters (`codex`, `claude`, `agy`, `copilot`).

See [`docs/CRUX_VS_UPSTREAM.md`](docs/CRUX_VS_UPSTREAM.md) for the full source-level comparison.

## Key capabilities & guides

| Area | Summary | Guide |
| --- | --- | --- |
| **Configuration** | Executable `cruxrc` (Bash builtins) and schema-validated `crux.json`, skills, and permissions. | [`docs/config/README.md`](docs/config/README.md) |
| **Provider plugins** | Data-only JSON manifests (`provider`, `provider-preset`, `image-provider`), SHA-256 exact-digest trust, and host-owned transports. Built-in GitHub Copilot + Codebase Index work out of the box. | [`docs/provider-plugins/README.md`](docs/provider-plugins/README.md) |
| **Remote workspaces** | TLS 1.3 mTLS pairing, client-owned runtime authority, live revocation, and OS daemon management (`crux server setup`, `crux connect`). | [`docs/remote-workspaces.md`](docs/remote-workspaces.md) |
| **Web & desktop client** | Local loopback browser UI (`crux web`) and Electron desktop app supporting local projects, remote connections, path privacy, and instruction editors. | [`web/README.md`](web/README.md) |
| **Subagent scripting** | Session-bound `crux subagent` CLI and `subagent_script` JS runtime for concurrent tasks, steering, worktrees, and continuation. | [`docs/subagent-scripting.md`](docs/subagent-scripting.md) |
| **Hooks** | `PreToolUse` commands to allow, deny, halt, rewrite tool input, or inject context. | [`docs/hooks/README.md`](docs/hooks/README.md) |
| **CLI compatibility** | Optional, reversible `codex`, `claude`, `agy`, and `copilot` hard-link aliases (`crux alias install`). | [`docs/compatibility/README.md`](docs/compatibility/README.md) |
| **Crux vs. Crush** | Source-level technical divergence reference comparing modern Crux and upstream Crush. | [`docs/CRUX_VS_UPSTREAM.md`](docs/CRUX_VS_UPSTREAM.md) |

Crux also includes durable project plans, scoped auto-memory, standalone HNSW semantic codebase indexing (`codebase_search`), custom `.md` subagents, image generation/editing (`imagegen`), browser-authenticated fetch, and local process traffic capture.

## Provider system & schemas

GitHub Copilot is Crux's main built-in mode when no provider plugins or presets are installed (its catalog is fetched from `models.dev` and cached for 24 hours). Optional legacy provider metadata is available in [`plugins/provider-presets/README.md`](plugins/provider-presets/README.md).

Provider bundles are strictly data-only (Draft 2020-12 JSON Schema, no executable code, exact SHA-256 digest trust):

```sh
crux plugins list
crux plugins install ./path/to/provider.plugin
crux plugins install https://example.com/provider.git
crux plugins trust PLUGIN_ID --digest SHA256
```

Checked-in schemas:
- [`schema.json`](schema.json) — configuration
- [`provider-plugin.schema.json`](provider-plugin.schema.json) — full provider plugins
- [`provider-preset-plugin.schema.json`](provider-preset-plugin.schema.json) — provider presets
- [`image-provider-plugin.schema.json`](image-provider-plugin.schema.json) — image provider plugins

## Shell completions

Install dynamic Tab completions for sessions, connections, and directories:

```sh
crux completion --install zsh   # also accepts bash or fish
```

Or add `eval "$(crux completion zsh)"` / `eval "$(crux completion bash)"` / `crux completion fish | source` to your shell startup file.

## Backups & network diagnostics

- **Encrypted backups:** `crux export [archive]` and `crux import <archive>` create and restore Argon2id + AES-256-GCM encrypted archives of global config, `cruxrc`, provider bundles, trust/provenance, accounts, and saved connections.
- **Traffic recording:** Off by default. Enable per project with `option network-tracing true` (`cruxrc`) or `"options": {"network_tracing": true}` (`crux.json`), then inspect with `traffic_logs`. Known secrets are redacted in memory from logs, traffic DBs, errors, and API responses.

## Project documents

- [`docs/README.md`](docs/README.md) — guide index
- [`SECURITY.md`](SECURITY.md)
- [`RELEASES.md`](RELEASES.md)
- [`BRANDING.md`](BRANDING.md)
- [`THIRD_PARTY_NOTICES.md`](THIRD_PARTY_NOTICES.md)

## License and provenance

Crux retains the repository's [`FSL-1.1-MIT`](LICENSE.md) terms and applicable upstream notices. The current FSL terms prohibit competing commercial use until the future MIT license becomes effective for the applicable source version. Notices for source integrated into the repository and embedded third-party assets are documented in [`THIRD_PARTY_NOTICES.md`](THIRD_PARTY_NOTICES.md).

Charmbracelet, Charm, and Crush names and marks are retained only for factual attribution, dependency identification, migration guidance, or preserved legal notices. Crux branding and runtime identity are independently maintained.
