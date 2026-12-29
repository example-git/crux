---
name: crux-config
description: Use to configure or troubleshoot Crux settings, cruxrc, crux.json, provider plugins and presets, authentication, models, remote configuration, instructions, memory, summarization, LSP, MCP, hooks, skills, permissions, and tool visibility.
---

# Configure Crux

## Find the effective setting first

1. Identify the running client, working directory, local or remote workspace, and intended scope (session, workspace, or global). A saved session model can differ from the default for new sessions.
2. Use `crux_info` when available. Check `config_files`, `data_directory`, active models, providers and integrations. Use `crux_logs` for load or connection errors. Enable inactive tools with `tool_palette` if available. Never dump credentials, entire config files, auth stores or traffic into a reply.
3. Check the **matching binary**: `crux schema` prints the configuration schema. For example, `crux schema | jq '."$defs".Options.properties | keys'`. Other targets: `provider-plugin`, `provider-preset-plugin`, `image-provider-plugin`, `provider-branding`, `remote-runtime`. Configuration schema alone cannot tell you which providers are installed. Check `crux plugins list --json` and `crux models` in the relevant environment.
4. Preserve the user's format. Edit the narrowest authoritative source, not every matching file. In the TUI, `alt+,` opens Settings; check the selected scope. After a change, report where it lives, whether a restart is needed, and what was actually verified. Recheck effective state rather than assuming a successful write changed an existing session.

## Locations and precedence

File merge order, **lowest to highest**:

- System configuration, then user `crux.json`, then user `cruxrc`. The user directory is `CRUX_GLOBAL_CONFIG` if set, otherwise `$XDG_CONFIG_HOME/crux` or `~/.ai-cli/crux` (`%USERPROFILE%\.ai-cli\crux` on Windows).
- Machine-managed global data `crux.json` (no executable config in data directories).
- Project files from Git root down to the working directory, or just the working directory outside Git. Within each directory: `crux.json`, `.crux.json`, `cruxrc`, `.cruxrc`. A nearer directory takes precedence.

Data defaults to `~/.ai-cli/data/crux` or `%LOCALAPPDATA%\crux` on Windows; `CRUX_GLOBAL_DATA` overrides it. Workspace state includes `workspaces/<slug>/crux.json`. Use Crux controls for managed settings, account storage and plugin trust. Don't guess the slug, edit digests, or create `.crux/crux.json` for a workspace setting.

For remote work, distinguish client-owned providers, accounts, models and runtime controls from server workspace files. Fix a missing client provider on the client. Never copy credentials to the server or substitute a server account. If runtime negotiation fails, compare client and daemon versions before changing auth.

## Providers, accounts and models

For authoring or repairing a provider bundle or preset, load `provider-plugins`. It includes the manifest guide and examples.

- **Installed plugin or preset:** check ID, version, enabled/trusted state and exact bundle ownership. If unavailable, restore the intended bundle or let the user select another provider. Don't recreate its ID as a custom endpoint. Bundles are declarative, not executable extensions.
- With authorization, install a reviewed local bundle using `crux plugins install /path/to/name.plugin`. To replace an existing version use `crux plugins install /path/to/name.plugin --update` from the intended workspace. Check references in other workspaces separately. Restart Crux after bundle changes.
- Use the provider's declared sign-in method in Crux (API key, browser OAuth or device code as offered). Check the selected account and any required environment variable in the launching process. Do not paste tokens into project files. Plugin-specific `providers.<id>.configuration` must match the bundle's `configuration.schema`.
- **Independent OpenAI-compatible endpoint:** choose a new ID. Example `cruxrc` (replace URL, model ID and limits with actual service values):

```bash
provider add lab --type openai-compat --base-url 'http://127.0.0.1:8000/v1' \
  --api-key "${LAB_API_KEY:?set LAB_API_KEY}" --discover-models false
model add lab/chat --name Chat --context-window 32768 --default-max-tokens 4096
model large lab/chat --max-tokens 4096
model small lab/chat
```

Equivalent JSON for the provider and defaults:

```json
{
  "providers": {
    "lab": {
      "type": "openai-compat", "base_url": "http://127.0.0.1:8000/v1",
      "api_key": "${LAB_API_KEY:?set LAB_API_KEY}", "discover_models": false,
      "models": [{"id":"chat", "name":"Chat", "context_window":32768, "default_max_tokens":4096}]
    }
  },
  "models": {
    "large": {"provider":"lab", "model":"chat", "max_tokens":4096},
    "small": {"provider":"lab", "model":"chat"}
  }
}
```

Use `discover_models` for supported discovery. Distinguish a model catalog entry from a slot selection. `model add` requires an existing provider; `model large` and `model small` without arguments print the selection. Large handles the main conversation and readable summaries; small supports tasks such as titles and suggestions. Check memory consolidation separately.

- `provider add ID` merges fields. Other flags include `--name`, `--disable BOOL`, `--flat-rate BOOL`, `--extra-header KEY VALUE`, `--extra-body JSON`, `--provider-options JSON`, `--configuration JSON`, `--system-prompt-prefix TEXT`, `--tooling-instructions crux|native`. `provider remove ID` removes its models too.
- `model add PROVIDER/ID` also accepts `--can-reason BOOL`, `--supports-images BOOL`, `--reasoning-effort`, and `--price-input`, `--price-output`, `--price-cache-create`, `--price-cache-hit`. Remove with `model remove PROVIDER/ID`.
- Slot flags include `--think`, `--reasoning-effort`, `--max-tokens`, `--temperature`, `--top-p`, `--top-k`, `--frequency-penalty`, `--presence-penalty`, `--provider-options JSON`. Use only controls and levels supported by the selected model.
- Codex `models[].use_responses_lite` is a **bundle catalog** boolean, not a slot flag. Explicit live values override the bundle, including `false`; omission preserves its value. Do not infer protocol support from a model name.

## Script and JSON behavior

`cruxrc` uses embedded Bash with Crux builtins, not commands to run in an ordinary terminal. Statements run in order. Quote expansions; use `source` for reviewed includes. `CRUX_VERSION` is available in the script. `remove` also accepts `rm` for entity commands.

Review both formats before loading untrusted projects. JSON supports shell expansion in selected fields including provider API keys, base URLs and extra headers, MCP command/args/env/headers/URL and LSP command/args/env. `extra_body` is literal JSON. Unset variables can become empty; use `${VAR:?message}` for required secrets. `$(command)` can execute at load time. Hook commands execute on their event.

## Behavior, instructions and memory

`option KEY VALUE` sets a script option. Don't invent script flags by translating JSON names. For fields without a builtin use Settings or the matching JSON schema.

- Booleans: `debug`, `debug-lsp`, `auto-lsp`, `progress`, `auto-summarize`, `default-providers`. The last two invert the stored disable flags. `network-tracing` is separate from debug logging; HTTP/WS traces can contain sensitive data. Enable only on explicit request.
- Summaries: `summarization-context-cap` and `summarization-max-tokens` take integers (0 uses model defaults). `summarization-fast-mode` is Codex priority for summaries; `codex-compaction-v2` is experimental. Don't change the small model to tune summary length.
- JSON `options.request_timeout` is an inactivity timeout in seconds. `options.cache_warm_interval_seconds` controls cache keepalives during long tool runs (0 disables). Check `options.storage_cleanup` before changing retention.
- Strings: `notifications`, `data-directory`, `initialize-as`, `response-verbosity` (low/medium/high), `analysis-effort` (none/low/medium/high/xhigh/max where supported). Codex maps the last two to `text.verbosity` and `reasoning.effort`.
- `option ui` keys: `compact BOOL`, `transparent BOOL`, `diff unified|split`, `scrollbar default|always|never`, `completions-max-depth N`, `completions-max-items N`.
- Repeat `option context-path PATH`, `global-context-path`, `skill-path` or `disable-skill` once per value. `option reset KEY` clears a list in the script.

Use the Instructions menu's effective preview. `options.instruction_mode` selects `all`, `project` (without tooling), or `native` (tooling without project context). Independently, `providers.<id>.tooling_instructions` chooses `crux` or the provider's declared `native` text. Neither removes dynamic runtime, memory, MCP or provider context. `~/.ai-cli/instructions/<provider-id>.txt` adds uncached user text; it does not replace tooling instructions.

`CRUX_DISABLE_AUTO_MEMORY=true` disables auto memory. `CRUX_AUTO_MEMORY_DIR` requires an absolute path; custom paths retain permission prompts and disable automatic background writes. Local OpenSight context has separate controls: `OPENSIGHT_HOME`, `OPENSIGHT_DISABLE=1`, `OPENSIGHT_TAG_FILTER`. Tags are not an access boundary. Don't route the host's personal profile into remote workspaces.

## Tools, permissions and skills

Diagnose a missing tool in order: registered and connected, allowed by policy, then active in this session.

- `permissions allow view ls` skips prompts (`permissions.allowed_tools`). `permissions deny bash` hides a tool (`options.disabled_tools`); it does not restore prompting.
- `options.enabled_tools` restricts availability; `options.blocked_tools` overrides it. `options.default_active_tools` sets startup activation. Use `tool_palette` for session changes, not to bypass policy. Tool patterns include `@lsp`, `@web`, `@mcp` and `*` globs.
- Shell policy is separate: `permissions block`, `unblock`, `safe` take command names; `blocklist` and `allow-metadata-fetch` take `on|off`. Don't relax policy to fix a missing executable.
- Check `CRUX_SKILLS_DIR`, configured `options.skills_paths` and project `.agents/skills`, `.crux/skills`, `.claude/skills`, `.cursor/skills`. A same-name user skill can shadow a builtin. `SKILL.md` needs YAML `name` and `description`; `user-invocable: true` exposes a command, `disable-model-invocation: true` makes it user-only. For agent definitions load `custom-agents`.

## MCP and LSP

```bash
mcp add files --type stdio --command node --args /absolute/path/server.js
mcp add service --type http --url 'https://example.org/mcp' --oauth true
lsp add go --command gopls --filetypes go --root-markers go.mod
lsp add typescript --command typescript-language-server --args --stdio
```

Both accept repeated `--args ARG`, `--env KEY VALUE`, plus `--timeout N`, `--disabled BOOL`. Use `mcp remove NAME` or `lsp remove NAME`. Check executable paths and environment on the host running the server.

- MCP: `stdio` (default), `http` or `sse`. Repeat `--header KEY VALUE`, `--enabled-tools TOOL` or `--disabled-tools TOOL`. OAuth options include `--oauth-client-id`, `--oauth-client-secret`, `--oauth-callback-port`. Use Commands → MCP Servers for workspace configuration and connection/auth status. It does not rewrite scripts.
- LSP: repeat `--filetypes TYPE` and `--root-markers MARKER`; `--init-options JSON` and `--options JSON` are distinct. Check root detection, `auto-lsp` and server diagnostics before changing tool permissions.

## Hooks

```bash
hook add PreToolUse --name check-shell --matcher '^bash$' --command './scripts/check-shell' --timeout 10
hook remove PreToolUse --name check-shell
```

These illustrate separate operations. Removing without `--name` clears the event. Events include `PreToolUse`, `PostToolUse`, `PostToolUseFailure`, `UserPromptSubmit`, `Stop`, `SubagentStop`, `SessionStart`, `PreCompact`.

Matching hooks receive JSON on stdin (event, session_id, cwd and applicable tool_name/tool_input). Environment includes `CRUX_EVENT`, `CRUX_SESSION_ID`, `CRUX_CWD`, `CRUX_PROJECT_DIR`, `CRUX_TOOL_NAME`, `CRUX_TOOL_INPUT_COMMAND`, `CRUX_TOOL_INPUT_FILE_PATH`. Don't log raw input.

For a pre-tool decision exit 0 with JSON such as `{"decision":"deny","reason":"Protected path"}`. Optional `context` adds information; `updated_input` replaces input. Deny wins; the last nonempty replacement wins. Exit 2 blocks with stderr as reason, 49 halts the turn; other nonzero exits are nonblocking errors. Don't rely on an ordinary shell failure to deny a call.
