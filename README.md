# Crux

Crux is a terminal-first agentic coding harness and an independently maintained derivative of [Charmbracelet's Crush](https://github.com/charmbracelet/crush).

It provides an interactive coding session, repository tools, language-server integration, MCP support, permissions, hooks, skills, and a provider system built around strict declarative schemas.

> Crux is not affiliated with, sponsored by, endorsed by, or maintained by Charmbracelet, Inc.

## Demo

<strong><ins>The Codex, Claude.ai, and Gemini providers shown in this demo are not included with this software and must be created manually. The repository owner will not provide these plugins or a guide for creating or configuring them.</ins></strong>

![Crux demonstration using privately configured provider plugins](docs/assets/crux-demo.gif)

## Provider system

GitHub Copilot is Crux's main built-in mode when no provider plugins or presets are installed. Sign in with a Copilot-enabled GitHub account; no provider bundle is required. The same built-in GitHub integration also supports codebase indexing without a provider plugin. Indexing uses its own **GitHub Codebase Index** login and account, separate from Copilot inference credentials.

Crux treats provider integration as a host-controlled protocol boundary. Provider bundles describe configuration and capabilities as data; they do not load executable plugin code.

Two bundle types are supported:

- **Provider plugins** declare one provider, its models, configuration schema, authentication requirements, compatibility range, and the host operations it needs.
- **Provider presets** supply catalog metadata for an implementation already owned by the Crux Foundation runtime. They do not register or add runtime implementations.

The optional [Catwalk v0.51.23 migration preset catalog](plugins/provider-presets/README.md) provides individually installable static bundles for compatible legacy providers without restoring Catwalk runtime ownership.

The host retains control of credentials, HTTP and WebSocket transports, OAuth, request construction, response handling, persistence, and tool execution.

### Data-only bundles

Provider bundles cannot add Go code, WebAssembly, subprocesses, daemons, shell expansion, or arbitrary network behavior. Unknown ordinary fields fail validation, and unsupported required features make a bundle incompatible.

Installation is explicit. Crux validates the source, copies it into a host-owned immutable snapshot, and identifies it by a canonical SHA-256 digest. Trust applies only to those exact bytes. A changed, invalid, incompatible, revoked, or untrusted bundle remains inactive.

Git sources must use HTTPS and are never updated automatically.

### Schemas

The checked-in schemas are the canonical contracts for configuration and provider bundles:

- [Crux configuration schema](schema.json)
- [Provider plugin schema](provider-plugin.schema.json)
- [Provider preset schema](provider-preset-plugin.schema.json)

Raw repository URLs can be used by editors and bundle manifests:

```text
https://raw.githubusercontent.com/example-git/crux/main/schema.json
https://raw.githubusercontent.com/example-git/crux/main/provider-plugin.schema.json
https://raw.githubusercontent.com/example-git/crux/main/provider-preset-plugin.schema.json
```

The provider schemas use JSON Schema Draft 2020-12. Bundle compatibility is negotiated through explicit host API versions, host release constraints, and required or optional feature identifiers.

See [`docs/provider-plugins/README.md`](docs/provider-plugins/README.md) for the manifest format, trust model, installation lifecycle, rollout profiles, migration behavior, and examples.

### Plugin commands

```bash
crux plugins list
crux plugins install ./path/to/provider.plugin
crux plugins install https://example.com/provider.git
crux plugins trust PLUGIN_ID --digest SHA256
crux plugins rescan
```

Run `crux plugins --help` for the complete command and flag reference.

### Provider catalog

Copilot is core-owned. Its model catalog comes from the `github-copilot` section of [models.dev](https://models.dev/api.json), shared by the VS Code and Copilot CLI advertisement modes. Crux caches the catalog for 24 hours and refreshes it on provider loading or rescanning when the cache expires. If a refresh fails, Crux logs a warning and uses the last valid cache, or the bundled snapshot if no valid cache exists.

Optional legacy provider and model metadata comes only from trusted installed provider presets; full provider plugins remain available for integrations that require protocol, OAuth, transport, or request-policy behavior.

Install presets through the plugin manager. Historical `providers.json` files are not loaded, and Crux does not contact Charm's Catwalk service during startup.

See [`plugins/provider-presets/README.md`](plugins/provider-presets/README.md) for the optional preset catalog and installation commands.

## Using Crux

Build and install from the repository with the Go version declared in [`go.mod`](go.mod):

```bash
git clone https://github.com/example-git/crux.git
cd crux
./build.sh --install
```

Start an interactive session:

```bash
crux
```

Run a non-interactive request or resume a session:

```bash
crux run "Explain the current changes"
crux -s SESSION_ID
crux --continue
```

Common commands:

```bash
crux --help
crux models
crux login
crux accounts
crux session list
crux logs
```

Crux also includes durable plans, managed background tasks, project records, scoped memory, custom agents, and local traffic diagnostics. These features are exposed through the interactive UI and typed agent tools.

### Web and desktop client

Run `crux web --cwd /absolute/path/to/project` to serve the browser client on a local loopback address. The Electron desktop client uses the same native execution host and supports local projects and saved remote connections.

See [Web and desktop client](web/README.md) for setup, packaging, and development commands.

### Session privacy and instructions

Session-scoped path privacy replaces selected file and folder names with stable model-facing aliases while native tools retain access to the original paths. Protected image copies can be obscured without changing source files. The web client also supports inherited, appended, or replacement session instructions and editing native instruction files.

See [Path privacy](web/README.md#path-privacy) and [Instructions](web/README.md#instructions) for controls, scope, and behavior.

### Subagent scripting

Use `crux subagent` from Crux-launched shells and scripts, or the `subagent_script` agent tool, to start and coordinate managed subagents. Both interfaces are bound to the invoking session; the CLI receives its session ID and opaque API capability through environment variables. Commands return JSON and support listing, starting, reading output, waiting, stopping, and continuing tasks.

```sh
crux subagent start "Review the parser"
crux subagent wait a12345678
crux subagent script workflow.js
```

See [Subagent scripting](docs/subagent-scripting.md) for the environment contract, Python and JavaScript examples, and task ownership rules.

### Shell completions

Load completions directly from the installed executable by adding one line to your shell startup file:

| Shell | Startup file | Loading line |
| --- | --- | --- |
| Zsh | `~/.zshrc` | `eval "$(crux completion zsh)"` |
| Bash | `~/.bashrc` | `eval "$(crux completion bash)"` |
| Fish | `~/.config/fish/config.fish` (or `$XDG_CONFIG_HOME/fish/config.fish`) | `crux completion fish \| source` |

Or let Crux append the line if it is missing:

```sh
crux completion --install zsh
# Also accepts bash or fish.
```

Installation preserves the file's existing contents and prints the command to load completions into the current shell immediately. No separate completion script needs to be installed. A renamed executable uses its invoked name throughout; for example, `crux-dev completion --install zsh` installs `eval "$(crux-dev completion zsh)"`.

Generation and Tab-completion requests use the current CLI command tree and skip normal application startup, including dotenv loading, compatibility dispatch, profiling, and workspace initialization. Zsh's generated script initializes `compinit` only when completion support has not already been enabled. Add `--no-descriptions` to a generation command to omit completion descriptions.

Dynamic values are loaded when you press Tab:

- `crux --session <Tab>` and `crux run --session <Tab>` suggest session IDs with titles. UUID and session-hash prefixes are supported.
- `crux session show|delete|rename <Tab>` completes the session ID argument.
- `crux --connection <Tab>` suggests saved connection names with server addresses.
- `crux --cwd <Tab>` suggests known project directories, falling back to directory completion when none match. `--data-dir` completes directories.

Local session completion respects `--cwd`, `--data-dir`, and configured data-directory precedence. Without an explicit `--data-dir`, it reads configuration, including evaluating trusted `cruxrc` files, but does not initialize providers or migrate the session database. With `--connection` or an explicit `--host`, session flags query the selected server's existing workspace for the requested path. Completion never starts a server or creates a remote workspace; a missing workspace or unavailable server reports a completion error rather than suggesting unrelated local sessions. The `session` management subcommands remain local, matching their execution behavior.

### Local CLI compatibility

The built-in, unofficial compatibility layer can expose collision-safe `codex`, `claude`, `agy`, and `copilot` hard links for automation that expects those command contracts. All researched root flags are accepted, with unenforceable options documented as no-ops. Alias installation is explicit, reversible, and toggleable; normal `crux` invocation is unchanged. See [`docs/compatibility/README.md`](docs/compatibility/README.md) for installation, flags and protocols, no-op behavior, PATH management, removal, and non-affiliation terms.

```sh
crux alias install --all
crux alias install codex
crux alias uninstall codex
crux alias uninstall --all
```

Alias management is included in the core executable. Select one provider (`codex`, `claude`, `antigravity`/`agy`, or `copilot`) or `--all`; removing one alias preserves the others.

## Configuration

Crux supports JSON configuration and executable `cruxrc` shell configuration. Repository configuration is trusted input: `cruxrc` is shell code, and command substitutions in JSON can execute commands.

A minimal JSON file can reference the configuration schema:

```json
{
  "$schema": "https://raw.githubusercontent.com/example-git/crux/main/schema.json"
}
```

Within a project directory, precedence from lowest to highest is:

1. `crux.json`
2. `.crux.json`
3. `cruxrc`
4. `.cruxrc`

For each MCP server, an explicitly supplied `args`, `env`, `headers`, `enabled_tools`, or `disabled_tools` collection replaces that collection from lower-priority configuration layers. Omitted collections inherit; an empty array or object clears the collection.

Crux uses `CRUX_*` environment variables and isolated Crux configuration, data, cache, database, log, and socket paths. It does not automatically read or modify legacy Crush state. An optional manual migration helper is available at [`scripts/migrate-crush-to-crux.sh`](scripts/migrate-crush-to-crux.sh).

### Provider and account backups

`crux export [archive]` creates a password-encrypted archive containing global provider configuration, installed provider bundles, plugin trust and provenance, stored accounts, and saved authenticated connections. Export prompts for the password twice and creates a private file without overwriting an existing archive.

`crux import <archive>` prompts for the archive password, authenticates and validates the complete archive before writing any data, then restores those provider and account files. Restart Crux after import so the restored configuration is loaded.

## Authenticated server connections

Remote Crux servers use TLS 1.3 mutual authentication with independently generated Ed25519 client and server identities. Private keys never leave the machine that creates them.

### Quick start

1. **On the server host (first time):**

   ```sh
   crux server setup
   ```

   Creates the server identity, prompts for a detected non-loopback advertise interface if `--advertise` is omitted, prints a one-time `crux connect <name> --pair <setup-code>` command, and installs/starts the OS user service (`launchd` on macOS; `systemd`, `OpenRC`, or `runit` on Linux). Pass `--foreground` to run in the current terminal instead, or `--workspace-root /srv/projects` (repeatable) to expose additional browse roots. For non-interactive wildcard binds (`0.0.0.0` / `[::]`), pass `--advertise tcp://HOST:PORT` explicitly.

2. **On the client machine:**

   ```sh
   crux connect box --pair SETUP_CODE
   ```

   Or press `alt+c` inside Crux, switch to **1 Remote Servers**, press `p`, and paste the setup code. The client pins the server certificate fingerprint, generates its own local private key, and opens the server's workspace browser once authorized. Single-use setup tokens authorize automatically by default; pass `--require-confirm` on the server to require interactive `[y/N]` approval.

3. **Connect anytime / add more clients:**

   - **Browse & open remote workspaces:** `crux connect box` (or `crux --connection box`, or `alt+c` → **2 Workspaces**).
   - **Open a remote directory directly:** `crux connect box --cwd /srv/projects/api`.
   - **Add another client without downtime:** run `crux server pair` on the host (or open `alt+c` → **4 Pair Incoming Clients** → `g`). If `crux server setup` detects the user service is already running, it switches to live `crux server pair` automatically.
   - **Force local mode:** `crux --local`.

Inside the full-screen remote workspace screen (`crux connect <name>`): press `1`/`2` or `Tab` (or click a tab) to switch between **Active & Idle Workspaces** and **Browse & Create Project**; `Enter` or click opens a workspace or enters a directory; `Backspace` goes to the parent; `←`/`→` cycles configured `--workspace-root` roots; `/` filters; `o` opens the current directory; `n` creates or clones a project; `d` closes an idle workspace; and mouse wheel / `PgUp`/`PgDn` scroll. Explicit `--cwd`, `--data-dir`, `--session`, `--continue`, `--yolo`, or `--channels` flags bypass the browser and attach directly.

If setup is interrupted before registration, rerun it to generate a new one-time code. If registration succeeded but service installation failed, run `crux server daemon install --host tcp://0.0.0.0:PORT --workspace-root /srv/projects`; identities and authorizations are retained.

### Manual pairing, inspection, and recovery

For offline pairing without an enrollment listener:

1. Server: `crux connections server-init` (prints the server public pairing code).
2. Client: `crux connections add NAME tcp://HOST:PORT SERVER_CODE` (prints the client public code).
3. Server: `crux connections authorize NAME CLIENT_CODE`.
4. Server: `crux server --host tcp://0.0.0.0:PORT --workspace-root /srv/projects`.

Run `crux connections --help` for the grouped CLI reference:

- **Client:** `crux connections pair`, `crux connections test`, `crux connections rename`, `crux connections remove [NAME...] [--offline|--all]`
- **Server:** `crux connections authorized`, `crux connections revoke NAME` (enforced live with zero restart; use the printed `--operation` retry if drain acknowledgement is incomplete), `crux connections revocations`, `crux server reset [--all-config]` (in `alt+c`, press `del`/`x` to remove with confirm, `X`/`ctrl+d` for instant delete, `C` to prune offline, click `[✕]`, or press `X` on **3 Server Service** / **4 Pair Incoming Clients** to reset the server)
- **Recovery:** `crux connections pending`, `crux connections recover OPERATION_ID`, `crux connections forget-pending OPERATION_ID --confirm-key-loss`

### Server service management (macOS & Linux)

```sh
crux server daemon status
crux server daemon start
crux server daemon stop
crux server daemon restart
crux server daemon logs --lines 100
crux server daemon uninstall
crux server reset              # uninstall service & reset server mTLS identity/clients
crux server reset --all-config # also back up and reset global user config & saved connections
```

macOS uses `launchd`; Linux supports `systemd`, `OpenRC`, and `runit`. Uninstall removes the service while retaining server identities, saved connections, and authorized clients; `crux server reset` clears server identity and client authorizations so you can run `crux server setup` fresh (`--all-config` also backs up `crux.json`/`cruxrc` to `~/.ai-cli/backups/` before resetting).

### Security & authority summary

The directory browser starts at the server user's home directory; repeatable `--workspace-root PATH` flags add permitted roots (symlinks are not followed). These roots constrain browsing and project creation, not unrestricted agent tools running as the daemon user.

Saved connections and private keys live in the private Crux global data directory. Plain unauthenticated TCP is restricted to loopback. A saved connection negotiates a client-owned runtime before transmitting private state (selected declarative bundles, assets, models, config, and credential bindings), keeping forwarded state in workspace memory without persisting credentials into server stores. See [Remote workspaces and pairing](docs/remote-workspaces.md) for full details on authority, refresh/recovery, disconnect grace, live revocation, and deployment limits.

## Network diagnostics

Crux does not perform automatic Charm release or provider-catalog checks. Model providers, configured remote MCP servers, explicit web tools, remote provider discovery, HTTPS plugin installation, and explicitly enabled semantic indexing can use the network.

HTTP and WebSocket traffic recording is **off by default**. To enable it for a project, add `option network-tracing true` to its `cruxrc`, or set `"options": {"network_tracing": true}` in its `crux.json`, then reopen the workspace. Set the option to `false` to override a global opt-in for a particular project. Each enabled workspace instance writes to a separate `<data-directory>/traffic/crux-<pid>-*.db` file rather than a shared global database. The `traffic_logs` tool reads the current workspace instance's database and reports queue drops and failed writes. A full recording queue drops diagnostic events instead of waiting for database writes and stalling response delivery.

Crux keeps a process-wide in-memory set of resolved API keys, OAuth tokens, client secrets, and manifest fields marked secret. Exact occurrences of those values are removed from logs, traffic diagnostics, errors, and API responses. This supplements structured field-name redaction rather than replacing it; unknown secrets and ordinary sensitive content can still appear. Treat the database as private.

## Project documents

- [`docs/compatibility/README.md`](docs/compatibility/README.md)
- [`docs/provider-plugins/README.md`](docs/provider-plugins/README.md)
- [`SECURITY.md`](SECURITY.md)
- [`RELEASES.md`](RELEASES.md)
- [`BRANDING.md`](BRANDING.md)
- [`THIRD_PARTY_NOTICES.md`](THIRD_PARTY_NOTICES.md)

## License and provenance

Crux retains the repository's [`FSL-1.1-MIT`](LICENSE.md) terms and applicable upstream notices. The current FSL terms prohibit competing commercial use until the future MIT license becomes effective for the applicable source version. Notices for source integrated into the repository and embedded third-party assets are documented in [`THIRD_PARTY_NOTICES.md`](THIRD_PARTY_NOTICES.md).

Charmbracelet, Charm, and Crush names and marks are retained only for factual attribution, dependency identification, migration guidance, or preserved legal notices. Crux branding and runtime identity are independently maintained.
