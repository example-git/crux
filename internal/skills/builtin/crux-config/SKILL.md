---
name: crux-config
description: Use when the user needs help configuring Crux — writing cruxrc (the Bash config format) or crux.json, setting up providers, models, LSPs, MCP servers, hooks, skills, permissions, or changing Crux behavior.
---

# Crux Configuration

Crux supports two config formats:

- **`cruxrc`** — a Bash script that builds config by calling Crux builtins.
  **Preferred.** Because it is real Bash you get includes, secrets,
  conditionals, and variables for free.
- **`crux.json`** — static JSON. Fully supported; see
  [Legacy JSON format](#legacy-json-format).

Both are discovered together and deep-merged. Priority (highest to lowest):

1. `.cruxrc` / `cruxrc` / `.crux.json` / `crux.json` (project-local,
   closer-to-cwd wins; Windows uses `.\.cruxrc` / `.\cruxrc`)
2. `$XDG_CONFIG_HOME/crux/cruxrc` or `~/.ai-cli/crux/cruxrc`
   (`%XDG_CONFIG_HOME%\crux\cruxrc` or
   `%USERPROFILE%\.ai-cli\crux\cruxrc` on Windows)

Data directories (`~/.ai-cli/data/crux` and `%LOCALAPPDATA%\crux`) contain
machine-owned JSON state (`crux.json`, workspace DBs, centralized settings, and
memories); Crux does not discover or execute a `cruxrc` from those locations.
The full-screen Settings view (`alt+,`) edits user-level settings directly
(General, Tools whitelist/blacklist/startup-active, Summarization, Storage &
Auto-Cleanup, Stats, Panels, and Memory Management).

If a directory has both `cruxrc` and `crux.json`, they merge (`cruxrc` wins
on conflicts) and Crux logs a warning.

## cruxrc at a glance

A `cruxrc` is a plain Bash script executed at load time with the same embedded
shell the `bash` tool uses. It builds config by calling builtins (`provider`,
`model`, `mcp`, `lsp`, `hook`, `permissions`, `option`). Statements run top to
bottom; later statements win, and `remove`/`reset` operate on anything defined
earlier or pulled in via `source`.

```bash
#!/usr/bin/env bash
# Includes and secrets are just Bash.
source ~/.ai-cli/crux/shared.sh

provider add anthropic --api-key "$ANTHROPIC_API_KEY"

model large anthropic/claude-sonnet-4-20250514 --max-tokens 16384
model small anthropic/claude-haiku-4-20250514

option skill-path ./skills
permissions allow view ls search edit
```

Values are ordinary Bash — quote and expand normally (`"$VAR"`, `$(cmd)`,
`${VAR:?required}`). A failing `$(command)` aborts the load.

`CRUX_VERSION` is exported into the script so you can feature-detect the
running Crux (it is the literal `devel` for local builds):

```bash
[[ "$CRUX_VERSION" != devel ]] && lsp add gopls --command gopls
```

## Commands

All entity commands are verb-first. `remove` accepts `rm` as an alias. Booleans
accept `true/false/1/0/yes/no`, case-insensitive.

### providers

```bash
provider add <id> [flags]    # define/update; repeated calls merge
provider remove <id>         # alias: rm — removes the provider and its models
```

Flags: `--name`, `--type` (`openai`, `openai-compat`, `anthropic`, or a local
type like `ollama`, `lmstudio`, `llamacpp`), `--api-key`, `--base-url`,
`--disable BOOL`, `--flat-rate BOOL`, `--discover-models BOOL`,
`--system-prompt-prefix TEXT`, `--tooling-instructions crux|native`,
`--extra-header KEY VALUE` (repeatable), `--extra-body JSON`,
`--provider-options JSON`.

Migrated providers such as DeepSeek are owned by optional provider presets. From
a Crux repository checkout, install the preset, restart Crux, and provide the
environment variable named by the preset:

```bash
crux plugins install ./plugins/provider-presets/deepseek.plugin
export DEEPSEEK_API_KEY="${DEEPSEEK_API_KEY:?set DEEPSEEK_API_KEY}"
```

Do not recreate a preset-owned provider with `provider add`. Without the exact
trusted preset, Crux retains its configuration and selected models as
unavailable rather than treating it as a generic endpoint.

`--tooling-instructions` defaults to `crux`. The `native` profile selects
provider-compatible tooling instructions when the registered provider declares
them:

```bash
provider add <provider-id> --tooling-instructions native
```

This changes system/tooling instruction text. It does not make requests
identical to official clients or guarantee provider-side classification.

### models

```bash
model add <provider>/<id> [flags]      # register a custom model (provider must exist)
model remove <provider>/<id>           # alias: rm
model large [<provider>/<id>] [flags]  # set the large slot; no arg prints it
model small [<provider>/<id>] [flags]  # set the small slot; no arg prints it
```

- `<provider>/<id>` is the same form `crux models` prints. A missing slash is
  an error. `model add` requires the provider to already exist.
- `model add` flags: `--name`, `--context-window N`, `--default-max-tokens N`,
  `--can-reason BOOL`, `--supports-images BOOL`, `--price-input F`,
  `--price-output F`, `--price-cache-create F`, `--price-cache-hit F`,
  `--reasoning-effort low|medium|high`.
- `model large`/`model small` flags: `--think`, `--reasoning-effort`,
  `--max-tokens N`, `--temperature F`, `--top-p F`, `--top-k N`,
  `--frequency-penalty F`, `--presence-penalty F`, `--provider-options JSON`.
- `model large` with no argument prints the current selection as `provider/id`,
  usable in `$(model large)`.

`large` is the primary coding model; `small` is used for summarization.

### mcp

```bash
mcp add <name> --type stdio|sse|http [flags]   # default type is stdio
mcp remove <name>                              # alias: rm
```

Flags: `--command CMD`, `--args ARG` (repeatable), `--env KEY VALUE`
(repeatable), `--url URL`, `--header KEY VALUE` (repeatable), `--timeout N`,
`--disabled BOOL`, `--disabled-tools TOOL` (repeatable), `--enabled-tools TOOL`
(repeatable), `--oauth BOOL`, `--oauth-client-id ID`, `--oauth-client-secret SECRET`,
`--oauth-callback-port PORT`.

```bash
mcp add github --type http \
  --url "https://api.githubcopilot.com/mcp/" \
  --header Authorization "Bearer $GH_PAT"

mcp add filesystem --command node --args /path/to/mcp-server.js
```

The **MCP Servers** entry in the `ctrl+p` Commands menu provides a
project-scoped form for the same fields. It writes structured
`.crux/crux.json` configuration, reconnects the affected servers, and reports
whether each server connected, needs authentication, or failed validation. It
does not rewrite executable `cruxrc` scripts.

### lsp

```bash
lsp add <name> --command CMD [flags]
lsp remove <name>                     # alias: rm
```

Flags: `--args ARG` (repeatable), `--env KEY VALUE` (repeatable),
`--filetypes TYPE` (repeatable), `--root-markers MARKER` (repeatable),
`--timeout N`, `--disabled BOOL`, `--init-options JSON`, `--options JSON`.

```bash
lsp add go --command gopls --env GOPATH "$HOME/go"
lsp add typescript --command typescript-language-server --args --stdio
```

### hooks

```bash
hook add <event> --command CMD [--name NAME] [--matcher REGEX] [--timeout N]
hook remove <event> [--name NAME]    # alias: rm; without --name clears the event
```

Only named hooks can be removed individually — give a hook `--name` if you
intend to remove it later. See [Hooks runtime](#hooks-runtime) for how hooks
execute (stdin payload, env vars, decisions).

```bash
hook add PreToolUse --matcher "^bash$" --command ".crux/hooks/no-haskell.sh" --name no-haskell
```

### permissions

```bash
permissions allow <tool> [<tool> ...]   # tools that skip permission prompts
permissions deny <tool> [<tool> ...]    # hide tools from the agent entirely
```

`deny` is the inverse of `allow`: it writes `options.disabled_tools`. A denied
tool is hidden from the agent, not merely prompted for.

For finer-grained tool policies (including `@group` aliases like `@lsp`, `@web`,
`@mcp` and `*` globs), configure `options.enabled_tools` (whitelist),
`options.blocked_tools` (blacklist, overrides whitelist), or
`options.default_active_tools` (startup baseline for `tool_palette`), or toggle
them interactively in `alt+,` → **2 Tools**.

### options

```bash
option <key> [value]
option reset <list-key>    # clear a list option back to empty
```

- **Boolean keys** (value optional, defaults `true`): `debug`, `debug-lsp`,
  `auto-lsp`, `progress`.
- **Boolean keys phrased positively** (stored as the negated field):
  `auto-summarize`, `default-providers`.
- **String keys**: `data-directory`, `initialize-as`, `notifications`,
  `response-verbosity` (`low|medium|high`), and `analysis-effort`
  (`none|low|medium|high|xhigh|max`). The final two apply to providers/models
  that declare those runtime controls (such as ChatGPT Codex).
- **UI settings**: `option ui compact BOOL`, `option ui diff unified|split`,
  `option ui transparent BOOL`, `option ui scrollbar default|always|never`,
  `option ui completions-max-depth N`, `option ui completions-max-items N`.
- **List keys** (singular, one value per call, repeatable): `context-path`,
  `global-context-path`, `skill-path`, `disable-skill`. Use `option reset <key>`
  to wipe inherited values (e.g. after `source`).

```bash
option progress false
option skill-path ./skills
option disable-skill crux-config
option response-verbosity high
option analysis-effort max
option ui compact true
option ui diff unified
```

The Instructions menu controls tooling and project-context selection, Crux
tooling sections, provider runtime values, and an optional plugin-native tooling
toggle. The native toggle appears only when the selected provider declares
nonblank native instructions. It replaces the static Crux tooling sections;
dynamic runtime, memory, MCP, and provider context remain independent additions.

`~/.ai-cli/instructions/<provider-id>.txt` is optional raw user-authored provider
context. When present, its text is appended as a dynamic, uncached instruction
section. Prompt construction never creates the file, never uses it as the native
toggle, and never lets it replace generated or plugin-native instructions. The
menu's explicit edit action may create the file for the user. The effective
preview shows the final typed sections and separates cached from uncached
content for Anthropic-compatible requests.

Codex runtime controls serialize as `text.verbosity` and `reasoning.effort`;
their `option` keys remain available for scripted configuration.

> [!IMPORTANT] These skill paths are loaded by default and do NOT need
> `skill-path`: `.agents/skills`, `.crux/skills`, `.claude/skills`,
> `.cursor/skills`.

## Hooks runtime

Hooks are user-defined shell commands that fire on agent lifecycle events:
`PreToolUse`, `PostToolUse`, `PostToolUseFailure`, `UserPromptSubmit`, `Stop`,
`SubagentStop`, `SessionStart`, and `PreCompact`. This behavior is the same
however the hook is defined (`hook add` or JSON).

### How hooks work

1. When an event fires, all matching hooks for that event (by `matcher` regex,
   or no matcher) run in parallel.
2. Duplicate commands are deduplicated — each unique command runs at most once.
3. The hook receives JSON on **stdin** and hook-specific **environment
   variables**.

Event names are case-insensitive and accept snake_case: `PreToolUse`,
`pretooluse`, `pre_tool_use`, `PRE_TOOL_USE` all work.

### Hook input (stdin)

```json
{
  "event": "PreToolUse",
  "session_id": "abc-123",
  "cwd": "/path/to/project",
  "tool_name": "bash",
  "tool_input": { "command": "ls -la" }
}
```

### Hook environment variables

| Variable                     | Description                                       |
| ---------------------------- | ------------------------------------------------- |
| `CRUX_EVENT`                | Event name (e.g. `PreToolUse`)                    |
| `CRUX_TOOL_NAME`            | Name of the tool being called                     |
| `CRUX_SESSION_ID`           | Current session ID                                |
| `CRUX_CWD`                  | Current working directory                         |
| `CRUX_PROJECT_DIR`          | Project root directory                            |
| `CRUX_TOOL_INPUT_COMMAND`   | Value of `command` from tool input (if present)   |
| `CRUX_TOOL_INPUT_FILE_PATH` | Value of `file_path` from tool input (if present) |

### Hook output

**Exit code 0** — hook succeeded. Stdout is parsed as JSON:

```json
{ "decision": "allow", "context": "optional context appended to tool result" }
```

- `decision`: `allow` to explicitly allow, `deny` to block, `none` (or omit).
- `reason`: explanation (used when denying).
- `context`: extra context appended to the tool result.
- `updated_input`: replacement JSON for the tool input; last non-empty wins.

**Exit code 2** — the tool call is blocked; stderr is the deny reason.

**Exit code 49** — halts the entire turn immediately; stderr is the halt reason.

**Any other exit code** — non-blocking error; the tool call proceeds.

### Decision aggregation

- **Deny wins over allow** — any deny blocks the call.
- **Allow wins over none** — a lone allow lets it proceed.
- Deny reasons and context strings are concatenated (newline-separated).
- For `updated_input`, the last non-empty value wins.

### Claude Code compatibility

Crux also accepts the Claude Code hook output format, so existing hooks work
unchanged:

```json
{
  "hookSpecificOutput": {
    "permissionDecision": "allow",
    "permissionDecisionReason": "Auto-approved",
    "updatedInput": { "command": "echo rewritten" }
  }
}
```

## User-invocable skills

Skills can be invoked as commands. Add `user-invocable: true` to the skill's
YAML frontmatter:

```yaml
---
name: my-skill
description: A skill that can be invoked as a command.
user-invocable: true
---
```

- Global skills appear as `user:skill-name`; project skills as
  `project:skill-name`.
- Add `disable-model-invocation: true` to keep a skill user-only (hidden from
  the model's available-skills list but still manually invocable).

## Environment variables

- `CRUX_VERSION` — exported into `cruxrc` at load; the running version (or
  `devel` for local builds).
- `CRUX_GLOBAL_CONFIG` — override global config location.
- `CRUX_GLOBAL_DATA` — override data directory location.
- `CRUX_SKILLS_DIR` — override default skills directory.
- `CRUX_DISABLE_AUTO_MEMORY` — set to a true boolean to disable project-scoped persistent memory, relevance recall, extraction, and consolidation.
- `CRUX_AUTO_MEMORY_DIR` — absolute memory-directory override; custom paths retain normal file permission prompts and disable automatic background writes.

## Legacy JSON format

`crux.json` is the original static format. It still works and merges with
`cruxrc`. Basic structure:

```json
{
  "$schema": "https://raw.githubusercontent.com/example-git/crux/main/schema.json",
  "models": {},
  "providers": {},
  "mcp": {},
  "lsp": {},
  "hooks": {},
  "options": {},
  "permissions": {}
}
```

The `$schema` property enables IDE autocomplete but is optional.

### cruxrc ↔ crux.json mapping

| cruxrc                             | crux.json                                             |
| ------------------------------------ | ------------------------------------------------------ |
| `provider add openai --api-key "$K"` | `providers.openai = {"api_key": "$K"}`                 |
| `provider add codex --tooling-instructions native` | `providers.codex.tooling_instructions = "native"` |
| `model add openai/gpt-x --name X`    | append to `providers.openai.models[]`                  |
| `model large openai/gpt-x`           | `models.large = {"provider":"openai","model":"gpt-x"}` |
| `mcp add gh --type http --url U`     | `mcp.gh = {"type":"http","url":"U"}`                   |
| `lsp add go --command gopls`         | `lsp.go = {"command":"gopls"}`                         |
| `hook add PreToolUse --command C`    | append to `hooks.PreToolUse[]`                         |
| `permissions allow view ls`          | `permissions.allowed_tools = ["view","ls"]`            |
| `permissions deny bash`              | `options.disabled_tools = ["bash"]`                    |
| `option skill-path ./skills`         | `options.skills_paths = ["./skills"]`                  |

### Shell expansion in crux.json

In JSON, only selected string fields are run through the embedded shell at load
time (in `cruxrc`, everything is native Bash so this table does not apply):

| Surface                                                         | Expansion                          |
| --------------------------------------------------------------- | ---------------------------------- |
| Provider `api_key`, `base_url`, `api_endpoint`, `extra_headers` | yes                                |
| Provider `extra_body`                                           | **no** (JSON passthrough)          |
| MCP `command`, `args`, `env`, `headers`, `url`                  | yes                                |
| LSP `command`, `args`, `env`                                    | yes                                |
| Hook `command`                                                  | runs via `sh -c`, not the resolver |

Supported constructs: `$VAR`, `${VAR}`, `${VAR:-default}`, `${VAR:+alt}`,
`${VAR:?message}`, `$(command)`. An unset variable expands to empty; a failing
`$(command)` is a hard error. A header that resolves to empty is dropped from
the request.

### Security note

Both formats are trusted code. `cruxrc` runs entirely, and any `$(...)` in
`crux.json` runs at load time, with the invoking user's shell privileges,
before the UI appears. Don't launch Crux in a directory whose config you
haven't reviewed.
