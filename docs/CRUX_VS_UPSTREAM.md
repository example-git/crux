# Crux and upstream Crush: technical divergence reference

Crux began as a fork of [Charmbracelet Crush](https://github.com/charmbracelet/crush),
but both projects have evolved independently across configuration, provider
execution, remote transport, tooling, automation, and session management. This
document is a source-level technical divergence reference comparing modern Crux
against modern Crush (`v1.2.1`). It covers capabilities unique to either product
and explains where shared concepts differ in implementation, ownership, and
limitations.

## Scope and method

Every claim below is grounded in direct inspection of the local Crux Go source
and the tagged upstream Crush `v1.2.1` Go source. Neither project's README,
release notes, or prior documentation was used as evidence. Low-level terminal
rendering plumbing (`internal/ui/`, `foundation/term*`) was not exhaustively
audited; where a subsystem or edge case was not inspected, no parity is claimed.

## Application identity, CLI, and persisted state

| Concern | Crux | Crush (`v1.2.1`) | Practical difference |
| --- | --- | --- | --- |
| Module, binary, and state | `github.com/example-git/crux`, `crux`, `.crux`, `crux.json`, `cruxrc`, `CRUX.md` / `CRUX.local.md`, centralized workspaces under `~/.ai-cli/data/crux/workspaces/` | `github.com/charmbracelet/crush`, `crush`, `.crush`, `crush.json`, `crushrc`, `CRUSH.md` / `CRUSH.local.md` | State directories, config filenames, and project context files do not overlap. |
| Permission CLI flags | `-y` / `--yolo` (boolean) on `root`, `run`, `web`. | `-y` (yolo, blocks dangerous commands), `-yy` / `--sysadmin` (disables blocklist, prints warning), `--normal` (overrides `default_mode`). `crush run` defaults to `normal`. | Crush separates yolo from sysadmin and supports overriding a permissive `default_mode`. |
| Clean start & prompt overrides | No `--clean` or `--prompt` CLI flags. | `--clean` (ephemeral isolated run, mutually exclusive with `--data-dir`/`--host`/`-s`/`-C`); repeatable `--prompt name=path` overriding builtin templates. | Crush supports clean-room runs and CLI prompt-template overrides. |
| Terminal resume & exit banner | Prints session resume hint on stderr; no OSC 7577 token handling. | Captures and unsets OSC 7577 (`ProgramResumeTokenEnv`) before spawning children; builds a safe resume command (dropping `--yolo`/`--sysadmin`/`--channels`) and renders configurable `exit_banner`. | Crush supports terminal Program Resume Protocol without propagating elevated flags. |
| Additional top-level commands | `web`, `connect`, `connections`, `alias`, `subagent`, `accounts`, `plugins`, `export`, `import`, `models`, `demo`, hidden `imagegen`. | `acp` (Agent Client Protocol server), `plugin` (GitHub Bash-script plugins), `update-providers`. | Distinct automation, web, remote-pairing, and protocol surfaces. |
| Encrypted backup | `crux export` / `crux import` (`internal/backup/backup.go`): Argon2id + AES-256-GCM encrypted tar.gz archives of config, `cruxrc`, `connections.json`, `accounts.json`, plugin trust/provenance, and plugin bundles, with transactional rollback on import. | No counterpart found. | Crux supports portable encrypted backup/restore of provider, plugin, and account state. |

## Providers, plugins, and authentication

Both products moved beyond static hardcoded provider lists, but they use
fundamentally different extension and ownership models.

### Extension model: declarative manifests vs. executable Bash plugins + jq gateways

- **Crux (`internal/providerplugin/`, `internal/providerregistry/`, `internal/providertransport/`, `internal/providertemplates/`):**
  - Provider, preset, and image-provider bundles are strictly **declarative**
    JSON manifests (`manifest.json` + optional `branding.json` + static text
    instruction profiles), validated offline against embedded Draft 2020-12 JSON
    schemas (`internal/providerplugin/manifest/offline_schema.go`).
  - Bundles carry exact SHA-256 content digests, trust/revocation state
    (`trust.json`), provenance (`provenance.json`), and non-symlink snapshot
    validation.
  - Wire execution is handled by Crux's compiled `internal/providertransport/`
    engine: declarative HTTP/SSE/WebSocket/Anthropic/Gemini/OpenAI-Responses
    operations, JSON/prompt pipelines, tool codecs, retry/error mappings,
    client-identity probes, and multi-step image workflows.
  - `internal/providertemplates/` materializes official APIs, local servers,
    embedded Catwalk presets, and custom declarative bundles.
- **Crush `v1.2.1` (`internal/plugins/`, `internal/gateway/`, `internal/oauth/spec.go`, `internal/discover/catalog.go`, `internal/agent/hyper/`):**
  - `crush plugin` installs GitHub repositories containing root-level `.sh`
    scripts (pinned by commit SHA and per-file SHA-256 in `.plugin.json`),
    executed as Bash at config load via `internal/shellconfig/`.
  - Custom providers can declare `AuthSpec` (OAuth 2.0 browser/device/auto with
    RFC 8414/OIDC discovery), `GatewaySpec` (in-process `jq` request/response
    and SSE event rewriters in `internal/gateway/`), `CatalogSpec` (`jq`-driven
    model catalog enrichment), and `UsageSpec` (`gjson` quota/meter readers).
  - Includes built-in Charm Hyper (`internal/agent/hyper/`) with Prism router
    headers and hypercredit balance tracking, plus built-in OpenAI (`codex`) and
    xAI (`grok`) OAuth flows (`internal/oauth/openai/`, `internal/oauth/grok/`).

### Provider, model, and account ownership

- **Crux:** `ProviderConfig` binds `owner`, `plugin`, and `preset` references;
  `internal/providerregistry/registry.go` enforces unique provider IDs, aliases,
  and account namespaces. Credential mutations, model selection
  (`UpdatePreferredModelForOwner`), and OAuth flows (`internal/providerauth/`,
  `internal/oauth/accounts/`) require exact owner matching, workspace-scoped
  generations, conditional CAS commits on `accounts.json`, and durable journals
  for crash recovery, review/reconciliation, and explicit retirement
  (`crux accounts history`, `abandon-publication`, `pending-oauth`,
  `retire-oauth`). When a provider's exact owner disappears, Crux marks it
  unavailable rather than silently adopting another provider with the same ID.
- **Crush `v1.2.1`:** Provider selection, credential saving, and OAuth token
  refresh are provider-ID based (`internal/config/config.go`,
  `internal/oauth/token.go`). Crush adds proactive ahead-of-expiry refresh
  windows (`ShouldRefreshAhead`, `JustIssued`), 6-byte SHA-256 refresh-token
  fingerprinting, strict 12-code RFC allowlisting in `TokenExchangeError.Error()`,
  and `Token.Redacted()` helpers, but has no multi-account namespace store,
  owner-bound mutation ledger, or cross-process CAS account journal.

## Remote execution, pairing, and transport

Both products have a client/server workspace architecture (`internal/server/`,
`internal/client/`, `internal/workspace/`), but their remote deployment models
diverge sharply.

### Crux: mTLS pairing, client-owned runtime authority, and peer-channel v2

- **Enrollment & mTLS (`internal/connection/`):** Ed25519 self-signed identities,
  TLS 1.3 mutual authentication, pinned server fingerprints, single-use
  temporary enrollment servers (`crux connect <name> --pair <code>`), explicit
  approval gates, crash-recoverable pending pairings, and live revocation with
  per-daemon drain acknowledgement (`crux connections revoke`, `revocations`,
  `abandon-revocation`, `audit-prune`).
- **Client-owned runtime (`internal/config/remote_runtime.go`, `internal/proto/peer_channel.go`, `internal/server/peer_channel.go`, `internal/server/peer_llm.go`):**
  Non-loopback remote servers run in client-runtime-only mode. Clients negotiate
  capabilities and publish revisioned `RemoteRuntimeProposal` updates over
  `crux-peer-channel-v2` (priority-queued WebSocket with monotonic sequencing,
  idempotency journal, and incremental transactions).
- **Server-to-client LLM relay (`internal/server/peer_llm.go`, `internal/client/peer_llm.go`):**
  The remote server can relay `Generate`, `Stream`, `GenerateObject`,
  `StreamObject`, `Compact`, `ResetConversationChain`, and `FetchProviderUsage`
  back to the owning client so credentials and provider execution stay on the
  client machine.
- **Local web client (`crux web`, `internal/webclient/`):** Serves an embedded
  web UI on loopback with strict Host/Origin/CSP guards, local workspace
  execution, and remote workspace attachment/proxying.

### Crush `v1.2.1`: loopback/TCP bearer auth, outbound WebSocket dial tunnel, and SSE

- **Transport & auth (`internal/server/server.go`, `internal/server/auth.go`, `internal/server/dial.go`):**
  Local Unix sockets enforce `peercred.UID == geteuid()` (`internal/peercred/`);
  TCP endpoints enforce loopback/cross-origin checks and optional static Bearer
  token (`CRUSH_SERVER_TOKEN`, constant-time SHA-256 compare). For remote
  exposure without opening inbound ports, `NewDialServer` opens an outbound
  WebSocket tunnel (`dialListener` with `/control` and `/data/<id>` frames and
  `CRUSH_SERVER_DIAL_TOKEN`).
- **Workspace events:** Uses HTTP SSE (`GET /v1/workspaces/{id}/events`) with
  `Last-Event-ID` replay buffer (1000 events / 5m), 15s pings, and resync
  notifications. Client workspaces send `os.Environ()` to the server on creation
  and rely on server-side configuration and credentials.
- **ACP server (`internal/acp/`, `crush acp`):** Exposes Crush as an Agent
  Client Protocol server over stdio for external IDEs/editors. Crux has no
  native `acp` subcommand (it exposes ACP only via the `copilot --acp`
  compatibility adapter).

## Agent runtime, tools, and subagents

### Subagents and orchestration

- **Crux:**
  - Custom `.md` subagent definitions (`~/.ai-cli/agents/`, `<cwd>/.ai-cli/agents/`)
    with YAML frontmatter, per-agent model/tool allowlists, and optional Python
    `script` tools (`internal/agent/agent_definitions.go`).
  - Unified durable task manager (`internal/task/`) backing background shells,
    background agents (`internal/agent/background_agent.go`), and image jobs
    (`internal/imagegen/jobs.go`), with crash recovery (`lost` state) and
    optional isolated git worktrees (`internal/agent/worktree_subagent.go`).
  - Programmatic subagent scripting (`internal/subagentscript/`, `crux subagent`):
    session-bound local HTTP bridge + embedded `goja` JavaScript runtime
    exposing `start`, `wait`, `wait_any`, `output`, `stop`, `continue`, `steer`,
    and `cleanup_worktree`.
- **Crush `v1.2.1`:**
  - Detached subagent dispatch tools (`agent_dispatch`, `agent_send`,
    `agent_stop`, `agent_status` in `internal/agent/agent_dispatch.go`) with
    per-session labels, transcript rehydration across restarts, incremental cost
    rollup, per-subagent model overrides, and auto-backgrounding of interactive
    `agent` / `agentic_fetch` calls after 60s (`agent_background.go`).
  - MCP channel auto-reply (`internal/agent/channelreply.go`): routes final
    assistant responses back to `<channel>` origins via explicit or
    auto-discovered MCP send tools.
  - Compaction memory ledger (`internal/db/compaction_ledger.sql.go`,
    `internal/agent/tools/recall.go`) and automatic plan persistence to
    `.crush/plans/<timestamp>-<slug>.md` (`internal/plan/`,
    `internal/agent/plan_persistence.go`).

### Shell, terminal, and credential prompting

- **Crux (`internal/shell/`, `internal/agent/tools/bash.go`, `internal/credprompt/broker.go`):**
  - `bash` supports foreground (with Ctrl+B detach), background, and interactive
    TTY (`tty=true`) modes, with configurable command/argument blocklists and
    non-chained read-only safe-command auto-approval.
  - `internal/credprompt/broker.go` runs a single Unix-socket broker translating
    both `__ssh-askpass` and `__pinentry-gpg` prompts into `question.Service`
    prompts.
- **Crush `v1.2.1` (`internal/shell/`, `internal/agent/tools/terminal.go`, `safe.go`, `custom.go`, `host.go`, `internal/pinentry/`, `internal/sshaskpass/`):**
  - Dedicated interactive PTY `terminal` tool (`start`, `read`, `write`, `paste`,
    `kill`, `handover`, `take`) backed by `xpty.Pty` + `cvt.SafeEmulator` with
    OSC 4/52/104 handling and user/agent keyboard handover.
  - AST-based read-only shell allowlist (`internal/agent/tools/safe.go`) with
    wrapper peeling (`env`, `nohup`, `nice`, `timeout`), per-command flag/operand
    policies, and `gitconfig.go` repo-config trust verification + git hardening
    (`core.fsmonitor=false`, `core.hooksPath=/dev/null`, `safe.bareRepository=explicit`).
  - Config-defined shell `custom_tools` (`internal/agent/tools/custom.go`),
    editor `Host` file/run bridge (`internal/agent/tools/host.go`), and separate
    GPG pinentry (loopback + terminal handover + TTL passphrase cache) and
    OpenSSH askpass (`internal/pinentry/`, `internal/sshaskpass/`) subsystems.

### Tooling unique to Crux

- **Path translation (`internal/pathtranslate/`):** Session-scoped deterministic
  HMAC-SHA256 path/basename/label masking and image censoring across prompts,
  shell commands, tool I/O, and provider metadata replay. No Crush counterpart.
- **Durable projects & auto-memory (`internal/projects/service.go`, `internal/automemory/`):**
  Markdown/YAML project documents with goal/criteria/task trees and paginated
  notes (`project_*` tools), plus scoped `memory_list`/`memory_upsert`/`memory_remove`.
  No Crush counterpart (Crush's `internal/projects/` only tracks recent project
  directories).
- **Semantic codebase index (`internal/codebaseindex/`, `codebase_search`):**
  Standalone partitioned HNSW/zstd semantic index with GitHub embeddings,
  checkpoint recovery, hybrid definition/doc supplementation, and AST-enriched
  Go reranking. No Crush counterpart.
- **Image generation & editing (`internal/imagegen/`, `imagegen` tool):**
  Background job manager supporting declarative image-provider plugins, Codex,
  OpenAI API key, and Google Flow backends with TOCTOU-safe input/output
  binding. No Crush counterpart.
- **Browser-authenticated fetch (`internal/cookieutil/`, `fetch_browser.go`):**
  Interactive consent-gated Chromium/Firefox cookie import with Cloudflare
  challenge relay for `fetch` / `agentic_fetch` `mode: user`. No Crush
  counterpart.
- **Traffic capture & provider diagnostics (`internal/trafficcapture/`, `traffic_logs*`):**
  Tmux + embedded CPython/mitmproxy (and macOS WireGuard/NetworkExtension)
  process traffic capture plus SQLite traffic inspection tools. No Crush
  counterpart.
- **External CLI compatibility adapters (`internal/compatibility/`, `crux alias`):**
  Executable-basename dispatch for `codex` (including `app-server` stdio JSON-RPC
  and schema/TS generation), `claude` (including WebSocket SDK), `agy`, and
  `copilot` (including ACP and SDK stdio), with reversible managed alias
  installation and PATH forwarding when disabled. No Crush counterpart.

### Shared infrastructure differences

- **Database (`internal/db/`):** Both use SQLite with `goose` migrations,
  `sqlc`, 32 MiB disk-space guards, and `Compact`/`Reclaim`. Crux adds
  read/write connection splitting (`split.go`) with a concurrent read-only pool
  and `path_translation_*` / `session_goals` / `session_model_selections` tables;
  Crush `v1.2.1` uses a single connection and adds `compaction_ledger`,
  `skills_toggle`, and `mcp_disabled`/`mcp_enabled` repo-override tables.
- **LSP (`internal/lsp/`):** Both wrap `powernap` with lazy auto-start and
  diagnostics waiting. Crush `v1.2.1` adds `os.Root`-confined `PlanEdit`/`Apply`
  with conflict detection (`ErrFileChanged`), declines server-initiated
  `workspace/applyEdit`, and adds pull-diagnostic support; Crux applies
  `workspace/applyEdit` via `internal/lsp/util/edit.go` and uses a debounced
  `changeQueue`.
- **Shell config (`internal/shellconfig/`):** Both support Bash-script config
  (`cruxrc` / `crushrc`) via `mvdan.cc/sh/v3`. Crux registers 7 builtins
  (`provider`, `model`, `mcp`, `lsp`, `permissions`, `hook`, `option`); Crush
  `v1.2.1` adds an 8th builtin (`tool` for `custom_tools`), exports env vars
  from the script, and adds `provider` flags for `auth.*`/`usage.*`/`gateway.*`/`catalog.*`.
- **MCP OAuth (`internal/oauth/mcp/`):** Both use lazy localhost callback
  receivers on ports `40704-40713` with flight coalescing and metadata fixups.
  Crux adds strict origin/destination pinning (`destination.go`) and session
  lifetime tracking (`lifetime.go`); Crush `v1.2.1` adds `Redirected()`/`OnSignIn()`
  headless hooks and automatic removal of permanently rejected tokens
  (`invalid_grant`/`invalid_client`/`unauthorized_client`/401).
