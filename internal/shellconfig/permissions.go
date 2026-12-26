package shellconfig

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
)

// handlePermissions implements the `permissions` builtin.
//
// Usage:
//
//	permissions allow <tool> [<tool> ...]
//	permissions deny <tool> [<tool> ...]
//	permissions unblock <cmd> [<cmd> ...]
//	permissions block <cmd> [<cmd> ...]
//	permissions safe <cmd> [<cmd> ...]
//	permissions blocklist on|off
//	permissions allow-metadata-fetch on|off
//
// "allow" adds tools to the allow-list (tools that skip permission prompts).
// "deny" hides tools from the agent entirely (options.disabled_tools) — the
// inverse of allow. "unblock", "block", "safe", "blocklist", and
// "allow-metadata-fetch" tune local workspace command and fetch restrictions
// globally or per project without editing Crux source code.
//
// Precedence: deny wins for tools. If a tool appears in both allow and deny,
// it is still removed from the agent's effective tool set via disabled_tools.
func handlePermissions(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	b := configBuilderFromCtx(ctx)
	if b == nil {
		return nil
	}
	if len(args) < 2 {
		return usage(stderr, "usage: permissions allow|deny|unblock|block|safe|blocklist|allow-metadata-fetch <args...>")
	}

	switch args[1] {
	case "allow":
		return permissionsAllow(b, args, stderr)
	case "deny":
		return permissionsDeny(b, args, stderr)
	case "unblock":
		return permissionsAppendList(b, "allowed_commands", args, stderr, "usage: permissions unblock <cmd> [<cmd> ...]")
	case "block":
		return permissionsAppendList(b, "blocked_commands", args, stderr, "usage: permissions block <cmd> [<cmd> ...]")
	case "safe":
		return permissionsAppendList(b, "safe_commands", args, stderr, "usage: permissions safe <cmd> [<cmd> ...]")
	case "blocklist":
		return permissionsToggleBlocklist(b, args, stderr)
	case "allow-metadata-fetch":
		return permissionsToggleBool(b, "allow_metadata_fetch", args, stderr, "usage: permissions allow-metadata-fetch on|off")
	default:
		return usage(stderr, fmt.Sprintf("permissions: unknown subcommand %q (expected allow, deny, unblock, block, safe, blocklist, or allow-metadata-fetch)", args[1]))
	}
}

func permissionsAllow(b *ConfigBuilder, args []string, stderr io.Writer) error {
	if len(args) < 3 {
		return usage(stderr, "usage: permissions allow <tool> [<tool> ...]")
	}
	perms := b.section("permissions")
	allowed, _ := perms["allowed_tools"].([]any)

	for _, tool := range args[2:] {
		if !containsAny(allowed, tool) {
			allowed = append(allowed, tool)
		}
	}
	perms["allowed_tools"] = allowed

	slog.Info("Permissions allowed in shell config", "tools", args[2:])
	return nil
}

// permissionsDeny hides tools from the agent by adding them to
// options.disabled_tools. It is the inverse of allow.
func permissionsDeny(b *ConfigBuilder, args []string, stderr io.Writer) error {
	if len(args) < 3 {
		return usage(stderr, "usage: permissions deny <tool> [<tool> ...]")
	}
	opts := b.section("options")
	disabled, _ := opts["disabled_tools"].([]any)

	for _, tool := range args[2:] {
		if !containsAny(disabled, tool) {
			disabled = append(disabled, tool)
		}
	}
	opts["disabled_tools"] = disabled

	slog.Info("Permissions denied in shell config", "tools", args[2:])
	return nil
}

func permissionsAppendList(b *ConfigBuilder, field string, args []string, stderr io.Writer, usageMsg string) error {
	if len(args) < 3 {
		return usage(stderr, usageMsg)
	}
	perms := b.section("permissions")
	items, _ := perms[field].([]any)
	for _, entry := range args[2:] {
		if !containsAny(items, entry) {
			items = append(items, entry)
		}
	}
	perms[field] = items
	slog.Info("Permissions list updated in shell config", "field", field, "items", args[2:])
	return nil
}

func permissionsToggleBlocklist(b *ConfigBuilder, args []string, stderr io.Writer) error {
	if len(args) != 3 {
		return usage(stderr, "usage: permissions blocklist on|off")
	}
	val, ok := parseOnOff(args[2])
	if !ok {
		return usage(stderr, fmt.Sprintf("permissions blocklist: invalid value %q (expected on or off)", args[2]))
	}
	perms := b.section("permissions")
	// "blocklist off" => disable_command_blocklist = true
	perms["disable_command_blocklist"] = !val
	slog.Info("Permissions command blocklist toggled in shell config", "enabled", val)
	return nil
}

func permissionsToggleBool(b *ConfigBuilder, field string, args []string, stderr io.Writer, usageMsg string) error {
	if len(args) != 3 {
		return usage(stderr, usageMsg)
	}
	val, ok := parseOnOff(args[2])
	if !ok {
		return usage(stderr, fmt.Sprintf("permissions %s: invalid value %q (expected on or off)", args[1], args[2]))
	}
	perms := b.section("permissions")
	perms[field] = val
	slog.Info("Permissions toggle updated in shell config", "field", field, "value", val)
	return nil
}

func parseOnOff(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "on", "true", "1", "yes":
		return true, true
	case "off", "false", "0", "no":
		return false, true
	default:
		return false, false
	}
}

// containsAny reports whether the slice already holds the given string value.
func containsAny(s []any, v string) bool {
	for _, item := range s {
		if str, ok := item.(string); ok && str == v {
			return true
		}
	}
	return false
}
