// Package providerplugins supplies the published authoring references to Crux.
package providerplugins

import "embed"

//go:embed README.md examples/*/manifest.json examples/deepseek-preset.plugin/branding.json examples/responses-oauth.plugin/instructions/native.txt
var references embed.FS

// ReadFile reads a reference relative to the provider plugin guide.
func ReadFile(name string) ([]byte, error) {
	return references.ReadFile(name)
}
