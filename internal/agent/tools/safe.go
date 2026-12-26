package tools

import (
	"runtime"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// safeCommands lists low-friction commands auto-approved without prompting.
//
// Security design note: Unlike upstream Crush's fail-closed AST safe-command
// filter, Crux intentionally keeps process/env/git inspection and debugging
// commands (such as kill, killall, set, unset, printenv, git branch/tag/remote/
// ls-remote) in this list. Crux's threat model assumes the operator trusts their
// local machine and workspaces and uses the agent for hands-on systems
// debugging; hard-blocking or re-prompting on these commands during incidents
// adds friction without defending a hostile-repo boundary.
var safeCommands = []string{
	// Bash builtins and core utils
	"cal",
	"date",
	"df",
	"du",
	"echo",
	"free",
	"groups",
	"hostname",
	"id",
	"kill",
	"killall",
	"ls",
	"printenv",
	"ps",
	"pwd",
	"set",
	"top",
	"type",
	"uname",
	"unset",
	"uptime",
	"whatis",
	"whereis",
	"which",
	"whoami",

	// Git
	"git blame",
	"git branch",
	"git config --get",
	"git config --list",
	"git describe",
	"git diff",
	"git grep",
	"git log",
	"git ls-files",
	"git ls-remote",
	"git remote",
	"git rev-parse",
	"git shortlog",
	"git show",
	"git status",
	"git tag",
}

// containsCommandChaining reports whether s contains shell metacharacters
// that enable command chaining or substitution.
func containsCommandChaining(command string) bool {
	file, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil || len(file.Stmts) != 1 {
		return true
	}
	statement := file.Stmts[0]
	if statement.Background || statement.Coprocess || len(statement.Redirs) != 0 {
		return true
	}
	call, ok := statement.Cmd.(*syntax.CallExpr)
	if !ok || len(call.Assigns) != 0 || len(call.Args) == 0 {
		return true
	}
	unsafe := false
	syntax.Walk(call, func(node syntax.Node) bool {
		switch node.(type) {
		case *syntax.CmdSubst, *syntax.ProcSubst:
			unsafe = true
		}
		return !unsafe
	})
	return unsafe
}

func init() {
	if runtime.GOOS == "windows" {
		safeCommands = append(
			safeCommands,
			// Windows-specific commands
			"ipconfig",
			"nslookup",
			"ping",
			"systeminfo",
			"tasklist",
			"where",
		)
	}
}
