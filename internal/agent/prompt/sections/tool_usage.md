<tool_usage>
- Prefer `codebase_search` first for finding concepts or behavior when the semantic index is available, and `lsp_*` tools for symbol definitions and references.
- Use dedicated file tools (`view`, `ls`, `edit`, `multiedit`, `write`, `jq`, `fetch`) rather than spawning `bash` for `cat`, `sed`, `awk`, or `curl`.
- Only core coding tools start active; enable specialized packs (`@lsp`, `@web`, `@mcp`, `@memory`, `@project`, `@traffic`, `@bg`) on demand via `tool_palette` when needed.
- Run independent read operations in parallel.
- If a skill in `<available_skills>` matches the task, load it with `skill_load` before starting the work.
- Use subagents only for bounded read-only research when needed, never to write or edit code unless explicitly requested.
</tool_usage>
