package config

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/example-git/crux/internal/env"
	"github.com/example-git/crux/internal/fsext"
)

// MigrateLegacyProjectStorage moves an existing in-repo .crux directory
// (conversation DB, WAL/SHM, tasks, file snapshots, traffic DBs, logs, and
// workspace crux.json) into the centralized user-level workspace directory
// before any database connection opens.
//
// Safety guarantees:
//  1. Every regular file is copied with fsync and verified by SHA-256 digest
//     in the destination BEFORE anything in the legacy directory is removed.
//  2. If the destination already contains a different crux.db, the legacy DB
//     is preserved alongside it as crux.legacy-<ts>.db (also SHA-256 verified)
//     instead of overwriting or dropping data.
//  3. If any copy or verification step fails, the legacy directory is left
//     completely untouched and an error is returned so callers can fall back.
func MigrateLegacyProjectStorage(workingDir, centralDir string) (migrated bool, err error) {
	if workingDir == "" || centralDir == "" {
		return false, nil
	}
	legacyDir := filepath.Clean(filepath.Join(workingDir, defaultDataDirectory))
	centralClean := filepath.Clean(centralDir)

	if sameOrMissing(legacyDir, centralClean) {
		return false, nil
	}

	// Ensure legacyDir is a real directory (never follow a symlinked .crux).
	info, err := os.Lstat(legacyDir)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false, nil
	}

	if err := os.MkdirAll(filepath.Dir(centralClean), 0o700); err != nil {
		return false, fmt.Errorf("create centralized workspaces root: %w", err)
	}

	// Fast path: destination doesn't exist yet -> copy into sibling staging
	// dir, verify every file's SHA-256, atomically rename into place, re-verify
	// in final destination, then remove legacyDir.
	if _, statErr := os.Stat(centralClean); os.IsNotExist(statErr) {
		stageDir := centralClean + ".migrating-" + rand.Text()
		defer func() {
			if stageDir != "" {
				_ = os.RemoveAll(stageDir)
			}
		}()

		digests, err := copyDirWithChecksums(legacyDir, stageDir)
		if err != nil {
			return false, fmt.Errorf("stage legacy .crux copy: %w", err)
		}
		if err := verifyDirChecksums(stageDir, digests); err != nil {
			return false, fmt.Errorf("verify staged legacy .crux copy: %w", err)
		}
		if err := os.Rename(stageDir, centralClean); err != nil {
			return false, fmt.Errorf("activate centralized workspace dir: %w", err)
		}
		stageDir = "" // committed

		if err := verifyDirChecksums(centralClean, digests); err != nil {
			return false, fmt.Errorf("post-rename verification failed: %w", err)
		}
		WriteWorkspaceStorageMetadata(centralClean, workingDir)
		if err := os.RemoveAll(legacyDir); err != nil {
			slog.Warn("Migrated legacy .crux storage but failed to remove old directory",
				"legacy_dir", legacyDir, "central_dir", centralClean, "error", err)
			return true, nil
		}
		slog.Info("Migrated legacy project storage to centralized user directory",
			"legacy_dir", legacyDir, "central_dir", centralClean, "files", len(digests))
		return true, nil
	}

	// Destination already exists: merge missing files safely, preserve any
	// distinct legacy crux.db under a timestamped filename, verify every
	// destination digest, and only then remove legacyDir.
	digests, err := mergeDirWithChecksums(legacyDir, centralClean)
	if err != nil {
		return false, fmt.Errorf("merge legacy .crux into centralized dir: %w", err)
	}
	if err := verifyDirChecksums(centralClean, digests); err != nil {
		return false, fmt.Errorf("verify merged legacy .crux copy: %w", err)
	}
	WriteWorkspaceStorageMetadata(centralClean, workingDir)
	if err := os.RemoveAll(legacyDir); err != nil {
		slog.Warn("Merged legacy .crux storage but failed to remove old directory",
			"legacy_dir", legacyDir, "central_dir", centralClean, "error", err)
		return true, nil
	}
	slog.Info("Merged legacy project storage into centralized user directory",
		"legacy_dir", legacyDir, "central_dir", centralClean, "files", len(digests))
	return true, nil
}

func maybeMigrateLegacyProjectStorage(workingDir, dataDir, configured string, environment env.Env, options configLoadOptions) {
	if options.previewReadOnly || options.globalOnly || options.providerDiscoveryOnly {
		return
	}
	// Never migrate when the user explicitly pinned a custom data directory.
	if dataDir != "" || configured != "" || workingDir == "" {
		return
	}
	centralDir := centralizedProjectDataDirFromEnvironment(workingDir, environment)
	if _, err := MigrateLegacyProjectStorage(workingDir, centralDir); err != nil {
		slog.Warn("Skipping legacy .crux migration; will retry next startup",
			"working_dir", workingDir, "central_dir", centralDir, "error", err)
	}
}

func sameOrMissing(legacyDir, centralDir string) bool {
	if legacyDir == centralDir {
		return true
	}
	lCanon, lErr := fsext.CanonicalPath(legacyDir)
	cCanon, cErr := fsext.CanonicalPath(centralDir)
	if lErr == nil && cErr == nil && lCanon == cCanon {
		return true
	}
	_, err := os.Lstat(legacyDir)
	return os.IsNotExist(err)
}

func shouldSkipMigrationFile(rel string) bool {
	base := filepath.Base(rel)
	return strings.HasSuffix(base, ".lock")
}

func copyDirWithChecksums(srcRoot, dstRoot string) (map[string]string, error) {
	if err := os.MkdirAll(dstRoot, 0o700); err != nil {
		return nil, err
	}
	digests := make(map[string]string)
	err := filepath.WalkDir(srcRoot, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if shouldSkipMigrationFile(rel) {
			return nil
		}
		dstPath := filepath.Join(dstRoot, rel)
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if entry.IsDir() {
			return os.MkdirAll(dstPath, 0o700)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		sum, err := copyFileVerified(path, dstPath, info.Mode().Perm())
		if err != nil {
			return err
		}
		digests[rel] = sum
		return nil
	})
	if err != nil {
		return nil, err
	}
	return digests, nil
}

func mergeDirWithChecksums(srcRoot, dstRoot string) (map[string]string, error) {
	digests := make(map[string]string)
	ts := time.Now().UTC().Format("20060102-150405")
	err := filepath.WalkDir(srcRoot, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil {
			return err
		}
		if rel == "." || shouldSkipMigrationFile(rel) {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		dstRel := rel
		dstPath := filepath.Join(dstRoot, dstRel)
		if entry.IsDir() {
			return os.MkdirAll(dstPath, 0o700)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if _, err := os.Stat(dstPath); err == nil {
			srcSum, err := sha256File(path)
			if err != nil {
				return err
			}
			dstSum, err := sha256File(dstPath)
			if err == nil && srcSum == dstSum {
				digests[dstRel] = dstSum
				return nil
			}
			// Preserve distinct DB / config files under a non-clobbering legacy name.
			ext := filepath.Ext(rel)
			base := strings.TrimSuffix(rel, ext)
			dstRel = fmt.Sprintf("%s.legacy-%s%s", base, ts, ext)
			dstPath = filepath.Join(dstRoot, dstRel)
		}
		sum, err := copyFileVerified(path, dstPath, info.Mode().Perm())
		if err != nil {
			return err
		}
		digests[dstRel] = sum
		return nil
	})
	if err != nil {
		return nil, err
	}
	return digests, nil
}

func copyFileVerified(src, dst string, mode os.FileMode) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return "", err
	}
	if mode == 0 {
		mode = 0o600
	}
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return "", err
	}
	hasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(out, hasher), in); err != nil {
		_ = out.Close()
		return "", err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return "", err
	}
	if err := out.Close(); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func verifyDirChecksums(root string, expected map[string]string) error {
	for rel, want := range expected {
		got, err := sha256File(filepath.Join(root, rel))
		if err != nil {
			return fmt.Errorf("verify %s: %w", rel, err)
		}
		if got != want {
			return fmt.Errorf("checksum mismatch for %s: got %s want %s", rel, got, want)
		}
	}
	return nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
