// Package home provides utilities for dealing with the user's home directory.
package home

import (
	"cmp"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

var homedir, homedirErr = os.UserHomeDir()

func init() {
	if homedirErr != nil {
		slog.Error("Failed to get user home directory", "error", homedirErr)
	}
}

// Dir returns the user home directory.
func Dir() string {
	return homedir
}

// Config returns the user config directory.
func Config() string {
	return cmp.Or(
		os.Getenv("XDG_CONFIG_HOME"),
		filepath.Join(Dir(), ".ai-cli"),
	)
}

// Data returns the user data directory.
func Data() string {
	return cmp.Or(
		os.Getenv("XDG_DATA_HOME"),
		filepath.Join(Dir(), ".ai-cli", "data"),
	)
}

// Short replaces the actual home path from [Dir] with `~`.
func Short(p string) string {
	if homedir == "" {
		return p
	}
	if p == homedir {
		return "~"
	}
	if !strings.HasPrefix(p, homedir) {
		return p
	}
	rest := p[len(homedir):]
	if len(rest) > 0 && !os.IsPathSeparator(rest[0]) {
		return p
	}
	return filepath.Join("~", rest)
}

// Long replaces a leading `~` (alone or followed by a path separator) with
// the actual home path from [Dir].
func Long(p string) string {
	if homedir == "" || !strings.HasPrefix(p, "~") {
		return p
	}
	if p == "~" {
		return homedir
	}
	if !os.IsPathSeparator(p[1]) {
		return p
	}
	return filepath.Join(homedir, p[2:])
}
