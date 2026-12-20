package providerplugin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/example-git/crux/internal/lock"
	"github.com/example-git/crux/internal/pubsub"
	"github.com/google/uuid"
)

// UninstallRequest controls removal of one installed provider plugin or preset bundle.
type UninstallRequest struct {
	RevokeTrust      bool
	ExpectedRevision uint64
}

// UninstallResult describes the removed bundle and resulting canonical snapshot.
type UninstallResult struct {
	RemovedPluginID   string
	RemovedProviderID string
	RemovedBundleName string
	RemovedDigest     string
	Snapshot          Snapshot
}

// Uninstall removes one installed bundle directory from the canonical host-owned
// plugin root, optionally clears its exact-digest trust & provenance entries so
// re-installation requires explicit trust, rescans, and publishes an event.
func (m *Manager) Uninstall(ctx context.Context, target string, request UninstallRequest) (UninstallResult, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return UninstallResult{}, errors.New("plugin or provider ID is required")
	}
	if strings.ContainsAny(target, `/\`) || target == "." || target == ".." {
		return UninstallResult{}, errors.New("invalid plugin uninstall target")
	}

	lockContext, cancel := context.WithTimeout(ctx, managerLockTimeout)
	defer cancel()
	release, err := lock.File(lockContext, m.paths.ManagerLock)
	if err != nil {
		return UninstallResult{}, fmt.Errorf("lock plugin removal: %w", err)
	}

	m.mu.Lock()
	if request.ExpectedRevision != 0 && request.ExpectedRevision != m.state.Revision {
		m.mu.Unlock()
		release()
		return UninstallResult{}, ErrStaleRevision
	}

	var matched *Status
	for i := range m.state.Plugins {
		candidate := m.state.Plugins[i]
		if candidate.ID == target || candidate.ProviderID == target || candidate.BundleName == target {
			c := candidate
			matched = &c
			break
		}
	}
	if matched == nil {
		m.mu.Unlock()
		release()
		return UninstallResult{}, ErrPluginMissing
	}

	bundleName := matched.BundleName
	if !strings.HasSuffix(bundleName, bundleSuffix) || !validEntryName(strings.TrimSuffix(bundleName, bundleSuffix)) {
		m.mu.Unlock()
		release()
		return UninstallResult{}, fmt.Errorf("bundle %q is not a valid removable entry", bundleName)
	}
	bundlePath := filepath.Join(m.paths.Bundles, bundleName)
	rel, relErr := filepath.Rel(m.paths.Bundles, bundlePath)
	if relErr != nil || rel != bundleName {
		m.mu.Unlock()
		release()
		return UninstallResult{}, errors.New("bundle path escapes plugin root")
	}
	info, statErr := os.Lstat(bundlePath)
	if statErr != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		m.mu.Unlock()
		release()
		return UninstallResult{}, fmt.Errorf("bundle %q is not a regular directory", bundleName)
	}

	stagedRemove := filepath.Join(m.paths.Bundles, ".remove-"+uuid.NewString())
	if err := os.Rename(bundlePath, stagedRemove); err != nil {
		m.mu.Unlock()
		release()
		return UninstallResult{}, fmt.Errorf("stage plugin removal: %w", err)
	}
	if err := os.RemoveAll(stagedRemove); err != nil {
		m.mu.Unlock()
		release()
		return UninstallResult{}, fmt.Errorf("remove plugin bundle: %w", err)
	}

	if request.RevokeTrust && len(matched.Digest) == 64 {
		if store, loadErr := loadTrustStore(m.paths.TrustFile); loadErr == nil {
			delete(store.Records, matched.Digest)
			if saveErr := saveTrustStore(m.paths.TrustFile, store); saveErr == nil {
				m.trust = store
			}
		}
		if prov, loadErr := loadProvenance(m.paths.ProvenanceFile); loadErr == nil {
			delete(prov.Records, matched.Digest)
			if saveErr := saveProvenance(m.paths.ProvenanceFile, prov); saveErr == nil {
				m.provenance = prov
			}
		}
	}

	m.mu.Unlock()
	release()

	snapshot, err := m.Rescan(ctx, 0)
	if err != nil {
		return UninstallResult{}, err
	}
	changedID := matched.ID
	if changedID == "" {
		changedID = matched.BundleName
	}
	m.events.Publish(pubsub.UpdatedEvent, Event{
		Revision:   snapshot.Revision,
		Kind:       "uninstalled",
		ChangedIDs: []string{changedID},
	})
	return UninstallResult{
		RemovedPluginID:   matched.ID,
		RemovedProviderID: matched.ProviderID,
		RemovedBundleName: matched.BundleName,
		RemovedDigest:     matched.Digest,
		Snapshot:          snapshot,
	}, nil
}
