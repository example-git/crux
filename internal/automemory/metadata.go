package automemory

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bmatcuk/doublestar/v4"
)

// Source identifies who last authored a memory topic.
const (
	SourceUser       = "user"
	SourceAgent      = "agent"
	SourceExtraction = "extraction"
	SourceDream      = "dream"
)

const maxAppliesToPatterns = 16

// metadata is the parsed frontmatter of one memory topic file. Fields beyond
// name/description/type are optional so older files stay valid.
type metadata struct {
	Name        string
	Description string
	Type        string
	Source      string
	Created     time.Time
	Updated     time.Time
	Session     string
	Pinned      bool
	AppliesTo   []string
}

func parseMetadata(content []byte) metadata {
	var meta metadata
	lines := strings.Split(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return meta
	}
	for _, line := range lines[1:] {
		line = strings.TrimSpace(line)
		if line == "---" {
			break
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		unquoted := strings.Trim(value, `"'`)
		switch strings.TrimSpace(key) {
		case "name":
			meta.Name = unquoted
		case "description":
			meta.Description = unquoted
		case "type":
			meta.Type = unquoted
		case "source":
			meta.Source = unquoted
		case "created":
			meta.Created, _ = time.Parse(time.RFC3339, unquoted)
		case "updated":
			meta.Updated, _ = time.Parse(time.RFC3339, unquoted)
		case "session":
			meta.Session = unquoted
		case "pinned":
			meta.Pinned, _ = strconv.ParseBool(unquoted)
		case "applies_to":
			meta.AppliesTo = parseAppliesTo(value)
		}
	}
	return meta
}

func parseAppliesTo(value string) []string {
	value = strings.TrimSpace(value)
	if value == "" || value == "[]" {
		return nil
	}
	var parsed []string
	if strings.HasPrefix(value, "[") && json.Unmarshal([]byte(value), &parsed) == nil {
		return normalizeAppliesTo(parsed)
	}
	return normalizeAppliesTo(strings.Split(strings.Trim(value, "[]"), ","))
}

func normalizeAppliesTo(patterns []string) []string {
	var out []string
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(strings.Trim(strings.TrimSpace(pattern), `"'`))
		if pattern == "" || strings.ContainsAny(pattern, "\n\r\x00") || slices.Contains(out, pattern) {
			continue
		}
		out = append(out, pattern)
		if len(out) == maxAppliesToPatterns {
			break
		}
	}
	return out
}

// effectiveSource treats files written before provenance existed as agent-authored.
func (m metadata) effectiveSource() string {
	if m.Source == "" {
		return SourceAgent
	}
	return m.Source
}

// protected reports whether background workers must not modify the topic.
func (m metadata) protected() bool {
	return m.Pinned || m.effectiveSource() == SourceUser
}

func renderMemoryFile(meta metadata, body string) string {
	var builder strings.Builder
	builder.WriteString("---\n")
	fmt.Fprintf(&builder, "name: %s\n", meta.Name)
	fmt.Fprintf(&builder, "description: %s\n", meta.Description)
	fmt.Fprintf(&builder, "type: %s\n", meta.Type)
	if meta.Source != "" {
		fmt.Fprintf(&builder, "source: %s\n", meta.Source)
	}
	if !meta.Created.IsZero() {
		fmt.Fprintf(&builder, "created: %s\n", meta.Created.Format(time.RFC3339))
	}
	if !meta.Updated.IsZero() {
		fmt.Fprintf(&builder, "updated: %s\n", meta.Updated.Format(time.RFC3339))
	}
	if meta.Session != "" {
		fmt.Fprintf(&builder, "session: %s\n", oneLine(meta.Session, 200))
	}
	if meta.Pinned {
		builder.WriteString("pinned: true\n")
	}
	if len(meta.AppliesTo) > 0 {
		encoded, _ := json.Marshal(meta.AppliesTo)
		fmt.Fprintf(&builder, "applies_to: %s\n", encoded)
	}
	builder.WriteString("---\n\n")
	builder.WriteString(strings.TrimSpace(body))
	builder.WriteString("\n")
	return builder.String()
}

// appliesToWorkspace reports whether a user-scope memory should load for the
// given workspace. An empty pattern list applies everywhere.
func appliesToWorkspace(patterns []string, workspace string) bool {
	if len(patterns) == 0 {
		return true
	}
	if workspace == "" {
		return false
	}
	workspace = filepath.ToSlash(filepath.Clean(workspace))
	home, _ := os.UserHomeDir()
	for _, pattern := range patterns {
		expanded := pattern
		if home != "" && (expanded == "~" || strings.HasPrefix(expanded, "~/")) {
			expanded = filepath.Join(home, strings.TrimPrefix(expanded, "~"))
		}
		expanded = filepath.ToSlash(filepath.Clean(expanded))
		if !strings.ContainsAny(expanded, "*?[{") {
			if workspace == expanded || strings.HasPrefix(workspace, strings.TrimSuffix(expanded, "/")+"/") {
				return true
			}
			continue
		}
		if ok, _ := doublestar.Match(expanded, workspace); ok {
			return true
		}
		if ok, _ := doublestar.Match(strings.TrimSuffix(expanded, "/")+"/**", workspace); ok {
			return true
		}
	}
	return false
}
