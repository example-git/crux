package providerpresets

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// FS embeds the 26 canonical Catwalk provider-preset bundles byte-for-byte so
// standalone Crux binaries can install them offline with exact canonical digests.
//
//go:embed *.plugin/manifest.json *.plugin/branding.json
var FS embed.FS

// BundleDirs returns the sorted list of embedded *.plugin directory names.
func BundleDirs() ([]string, error) {
	entries, err := fs.ReadDir(FS, ".")
	if err != nil {
		return nil, err
	}
	var dirs []string
	for _, entry := range entries {
		if entry.IsDir() && strings.HasSuffix(entry.Name(), ".plugin") {
			dirs = append(dirs, entry.Name())
		}
	}
	slices.Sort(dirs)
	return dirs, nil
}

// MaterializeBundle writes one embedded preset bundle into destRoot/<bundleDir>
// with exact bytes and private permissions for providerplugin.Manager.Install.
func MaterializeBundle(destRoot, bundleDir string) (string, error) {
	if !strings.HasSuffix(bundleDir, ".plugin") || strings.ContainsAny(bundleDir, `/\`) {
		return "", fmt.Errorf("invalid preset bundle directory %q", bundleDir)
	}
	entries, err := fs.ReadDir(FS, bundleDir)
	if err != nil {
		return "", fmt.Errorf("read embedded preset %q: %w", bundleDir, err)
	}
	targetDir := filepath.Join(destRoot, bundleDir)
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		return "", fmt.Errorf("create preset staging dir: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := fs.ReadFile(FS, path.Join(bundleDir, entry.Name()))
		if err != nil {
			return "", fmt.Errorf("read embedded preset file %s/%s: %w", bundleDir, entry.Name(), err)
		}
		if err := os.WriteFile(filepath.Join(targetDir, entry.Name()), data, 0o600); err != nil {
			return "", fmt.Errorf("write preset file %s: %w", entry.Name(), err)
		}
	}
	return targetDir, nil
}
