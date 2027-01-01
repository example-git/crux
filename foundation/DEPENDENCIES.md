# Local terminal and language-server packages

Crux vendors these packages under `foundation/` so it can adopt upstream fixes selectively while preserving its own behavior and security decisions. Even a small utility can introduce a new dependency in an update, pulling in an external copy of a component Crux already maintains.

Most packages have distinct local names to help coding agents follow imports to the implementation Crux actually uses. An upstream name can lead an agent to cite external source code or documentation that no longer matches the local API or behavior.

The table records the source revisions at import, relative to `github.com/charmbracelet/`. Each directory retains its upstream `LICENSE`; `liaison/protocol` also has its own license.

| Package | Upstream | Revision |
| --- | --- | --- |
| `ansi` | `x/ansi` | `v0.11.7` |
| `blacksite` | `x/exp/charmtone` | `v0.0.0-20260527151214-009e6338d40d` |
| `dispatch` | `x/editor` | `v0.2.0` |
| `golden` | `x/exp/golden` | `v0.0.0-20250806222409-83e3a29d542f` |
| `lexicon` | `x/exp/strings` | `v0.1.0` |
| `liaison` | `x/powernap` | `v0.1.6` |
| `ordered` | `x/exp/ordered` | `v0.1.0` |
| `outpost` | `x/term` | `v0.2.2` |
| `partition` | `x/exp/slice` | `v0.0.0-20260730164118-7e2d3e6c5238` |
| `spectrum` | `colorprofile` | `v0.4.3` |
| `switchboard` | `x/termios` | `v0.1.1` |
| `windows` | `x/windows` | `v0.2.2` |

`ansi` includes the parser and Kitty support, but not the unused iTerm2 and Sixel packages. `liaison` contains the LSP client at its root, with `config`, `protocol`, and `transport` subpackages. It omits the registry and preserves the original LSP client identifier on the wire.
