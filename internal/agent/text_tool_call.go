package agent

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode"

	fantasy "github.com/example-git/crux/foundation"
)

const (
	maxTextToolCallReply = 400
	maxTextToolCallArgs  = 3
)

var leakedToolCallJSON = regexp.MustCompile(`^\s*"?\s*:\s*\{.*\}\s*\}?\s*$`)

// textToolCall reports whether a reply that ran no tools is only a tool call
// emitted as plain text instead of a structured invocation.
func textToolCall(reply string, names []string) bool {
	reply = strings.TrimSpace(reply)
	if jsonToolCall(reply, names) {
		return true
	}
	if reply == "" || len(reply) > maxTextToolCallReply {
		return false
	}
	if leakedToolCallJSON.MatchString(reply) {
		return true
	}
	for line := range strings.SplitSeq(reply, "\n") {
		line = strings.Trim(strings.TrimSpace(line), "`")
		if line == "" {
			continue
		}
		name, rest, _ := strings.Cut(line, " ")
		if i := strings.IndexByte(name, '('); i > 0 {
			name, rest = name[:i], name[i:]
		}
		rest = strings.TrimSpace(rest)
		if !slices.Contains(names, name) || rest == "" {
			return false
		}
		if !strings.HasPrefix(rest, "(") && len(strings.Fields(rest)) > maxTextToolCallArgs {
			return false
		}
	}
	return true
}

func toolNames(agentTools []fantasy.AgentTool) []string {
	names := make([]string, 0, len(agentTools))
	for _, t := range agentTools {
		names = append(names, t.Info().Name)
	}
	return names
}

func jsonToolCall(reply string, names []string) bool {
	i := strings.IndexFunc(reply, unicode.IsSpace)
	if i < 0 {
		return false
	}
	name, rest := reply[:i], strings.TrimSpace(reply[i:])
	return slices.Contains(names, name) && strings.HasPrefix(rest, "{") && json.Valid([]byte(rest))
}
