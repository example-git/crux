Search files with embedded ripgrep (`rg`). Prefer this to shell searches for exact symbols, literals, regexes and file discovery. Respects ignore files. Use `mode: "files"` with a glob such as `**/*.go` to list paths without reading contents. Use `mode: "content"` to search text. Results default to {{ .DefaultResults }} across all paths; set `limit` up to {{ .MaxResults }}.

Examples:
- `rg -n -A 25 'func .*Reserve' internal/agent` → `{"mode":"content","pattern":"func .*Reserve","path":"internal/agent","after_context":25}`
- `rg -ilw timeout` in selected directories → `{"mode":"content","pattern":"timeout","ignore_case":true,"whole_word":true,"paths":["src","lib"],"includes":["*.go","*.ts"],"excludes":["*_test.go"],"output_mode":"files_with_matches"}`
- For per-file matching line counts use `output_mode: "count"`. For surrounding lines use `context` or `before_context` and `after_context` with the default content output. Use `multiline: true` for patterns spanning lines. In multiline mode, counts and the content limit apply to individual matches, not the lines they span.
