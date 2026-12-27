# Crux guides

| I want to… | Start here |
| --- | --- |
| Set project instructions, models or permissions | [Configuration](config/README.md) |
| Inspect a tool request or react to a failed call | [Hooks](hooks/README.md) |
| Run concurrent tasks from a Crux session | [Subagent scripting](subagent-scripting.md) |
| Run tools on another machine | [Remote workspaces and pairing](remote-workspaces.md) |
| Add a provider or a catalog preset | [Provider plugins](provider-plugins/README.md) |
| Connect an editor or script that expects another CLI | [Compatibility adapters](compatibility/README.md) |
| Compare Crux and Charmbracelet Crush | [Technical divergence reference](CRUX_VS_UPSTREAM.md) |

## Open the web client

Run `crux web` in the project directory and open the printed URL. The default listener is `127.0.0.1:0`, so the OS picks an available port. Press Ctrl+C in that terminal to stop the host.

```sh
crux web --continue             # Most recent session
crux web --session SESSION_ID   # Specific session instead
crux web --json                 # Print the ready URL as a JSON object
```

`--continue` and `--session` are mutually exclusive. The [web command](../internal/cmd/web.go#L27-L99) starts its own execution host and rejects `--host` and `--connection` at startup.
