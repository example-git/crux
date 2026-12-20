package providertemplates

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/oauth/accounts"
	"github.com/example-git/crux/internal/providerplugin"
	"github.com/example-git/crux/internal/providerregistry"
)

// RemoveMode controls whether removing a provider keeps saved config/credentials
// recoverable or purges them completely.
type RemoveMode uint8

const (
	RemoveBundleOnly RemoveMode = iota
	RemovePurgeAll
)

// WorkspaceMutator is the minimal subset of workspace.Workspace used by
// Provider Studio operations.
type WorkspaceMutator interface {
	Config() *config.Config
	RemoveProviderCredentials(scope config.Scope, owner providerregistry.RegistrationOwner) error
	RemoveConfigField(scope config.Scope, key string) error
	ReloadProviders(ctx context.Context) error
}

// Service coordinates local host provider bundle inspection, installation,
// removal, and live workspace reload.
type Service struct {
	DataDir  string
	CacheDir string
}

// DefaultService opens the canonical host-owned plugin directories matching
// config.FreshProviderScan.
func DefaultService() Service {
	return Service{
		DataDir:  config.GlobalWorkspaceDir(),
		CacheDir: config.GlobalCacheDir(),
	}
}

func (s Service) openManager(ctx context.Context) (*providerplugin.Manager, error) {
	dataDir := s.DataDir
	if dataDir == "" {
		dataDir = config.GlobalWorkspaceDir()
	}
	cacheDir := s.CacheDir
	if cacheDir == "" {
		cacheDir = config.GlobalCacheDir()
	}
	return providerplugin.NewManager(ctx, providerplugin.DefaultPaths(dataDir, cacheDir))
}

// Snapshot returns the current local host plugin snapshot.
func (s Service) Snapshot(ctx context.Context) (providerplugin.Snapshot, error) {
	manager, err := s.openManager(ctx)
	if err != nil {
		return providerplugin.Snapshot{}, err
	}
	defer manager.Close()
	return manager.Snapshot(), nil
}

// InstallTemplate stages, validates, installs, trusts, and reloads one shipped
// template or embedded Catwalk preset. For local servers it probes /v1/models
// first and uses discovered models when available.
func (s Service) InstallTemplate(ctx context.Context, entry TemplateEntry, ws WorkspaceMutator) (discoveredCount int, err error) {
	var discovered []foundation.ModelPreset
	if entry.IsLocalServer {
		discovered, _ = ProbeOpenAICompatModels(ctx, entry.Endpoint, "")
		discoveredCount = len(discovered)
	}
	tmpRoot, err := os.MkdirTemp("", "crux-template-*")
	if err != nil {
		return 0, fmt.Errorf("create template staging dir: %w", err)
	}
	defer os.RemoveAll(tmpRoot)

	bundleDir, err := MaterializeTemplate(tmpRoot, entry, discovered)
	if err != nil {
		return 0, err
	}
	manager, err := s.openManager(ctx)
	if err != nil {
		return 0, err
	}
	defer manager.Close()

	if _, err := manager.Install(ctx, providerplugin.InstallRequest{
		Source: bundleDir,
		Update: true,
		Trust:  true,
	}); err != nil {
		return 0, err
	}
	if ws != nil {
		if err := ws.ReloadProviders(ctx); err != nil {
			return discoveredCount, fmt.Errorf("installed %s, but reloading providers failed: %w", entry.Name, err)
		}
	}
	return discoveredCount, nil
}

// InstallCustom validates, stages, installs, trusts, and reloads a custom
// declarative provider bundle built from spec.
func (s Service) InstallCustom(ctx context.Context, spec CustomProviderSpec, ws WorkspaceMutator) (providerID string, err error) {
	tmpRoot, err := os.MkdirTemp("", "crux-custom-provider-*")
	if err != nil {
		return "", fmt.Errorf("create custom staging dir: %w", err)
	}
	defer os.RemoveAll(tmpRoot)

	bundleDir, _, providerID, err := MaterializeCustomBundle(tmpRoot, spec)
	if err != nil {
		return "", err
	}
	manager, err := s.openManager(ctx)
	if err != nil {
		return "", err
	}
	defer manager.Close()

	if _, err := manager.Install(ctx, providerplugin.InstallRequest{
		Source: bundleDir,
		Update: true,
		Trust:  true,
	}); err != nil {
		return "", err
	}
	if ws != nil {
		if err := ws.ReloadProviders(ctx); err != nil {
			return providerID, fmt.Errorf("installed %s, but reloading providers failed: %w", providerID, err)
		}
	}
	return providerID, nil
}

// DiagnoseSource inspects a local directory path (expanding leading ~/) before trust.
func (s Service) DiagnoseSource(ctx context.Context, source string) (providerplugin.DiagnosticReport, error) {
	source = expandUserPath(source)
	if source == "" {
		return providerplugin.DiagnosticReport{}, errors.New("bundle source path or HTTPS Git URL is required")
	}
	manager, err := s.openManager(ctx)
	if err != nil {
		return providerplugin.DiagnosticReport{}, err
	}
	defer manager.Close()
	return manager.Diagnose(ctx, providerplugin.DiagnoseRequest{Source: source})
}

// InstallSource installs and trusts a local directory or HTTPS Git bundle,
// optionally pinning an exact expected SHA-256 digest from prior inspection.
func (s Service) InstallSource(ctx context.Context, source, ref, expectedDigest string, ws WorkspaceMutator) (providerplugin.Snapshot, error) {
	source = expandUserPath(source)
	if source == "" {
		return providerplugin.Snapshot{}, errors.New("bundle source path or HTTPS Git URL is required")
	}
	manager, err := s.openManager(ctx)
	if err != nil {
		return providerplugin.Snapshot{}, err
	}
	defer manager.Close()
	snap, err := manager.Install(ctx, providerplugin.InstallRequest{
		Source:         source,
		Ref:            strings.TrimSpace(ref),
		ExpectedDigest: strings.TrimSpace(expectedDigest),
		Update:         true,
		Trust:          true,
	})
	if err != nil {
		return providerplugin.Snapshot{}, err
	}
	if ws != nil {
		if err := ws.ReloadProviders(ctx); err != nil {
			return snap, fmt.Errorf("installed bundle, but reloading providers failed: %w", err)
		}
	}
	return snap, nil
}

// RemoveProvider removes an installed bundle (RemoveBundleOnly) or additionally
// purges saved provider config, credentials, accounts, and dangling model
// selections pointing to providerID (RemovePurgeAll), then reloads providers.
func (s Service) RemoveProvider(
	ctx context.Context,
	pluginID, providerID string,
	owner providerregistry.RegistrationOwner,
	ownerSet bool,
	mode RemoveMode,
	ws WorkspaceMutator,
) error {
	target := strings.TrimSpace(pluginID)
	if target == "" {
		target = strings.TrimSpace(providerID)
	}
	if target == "" {
		return errors.New("provider target is required")
	}

	// Capture selected model cleanup needs before mutating config.
	var clearLarge, clearSmall bool
	if mode == RemovePurgeAll && ws != nil {
		if cfg := ws.Config(); cfg != nil {
			if cfg.Models[config.SelectedModelTypeLarge].Provider == providerID {
				clearLarge = true
			}
			if cfg.Models[config.SelectedModelTypeSmall].Provider == providerID {
				clearSmall = true
			}
		}
		if ownerSet {
			_ = ws.RemoveProviderCredentials(config.ScopeGlobal, owner)
			if owner.AccountNamespace != "" {
				_ = accounts.RemoveProvider(ctx, owner.AccountNamespace)
			}
		}
	}

	// Uninstall bundle if one exists in the plugin manager (custom inline-only
	// config providers may not have a bundle on disk).
	manager, err := s.openManager(ctx)
	if err != nil {
		return err
	}
	_, uninstallErr := manager.Uninstall(ctx, target, providerplugin.UninstallRequest{RevokeTrust: true})
	manager.Close()
	if uninstallErr != nil && !errors.Is(uninstallErr, providerplugin.ErrPluginMissing) {
		return uninstallErr
	}

	if mode == RemovePurgeAll && ws != nil && providerID != "" {
		_ = ws.RemoveConfigField(config.ScopeGlobal, "providers."+providerID)
		if clearLarge {
			_ = ws.RemoveConfigField(config.ScopeGlobal, "models.large")
		}
		if clearSmall {
			_ = ws.RemoveConfigField(config.ScopeGlobal, "models.small")
		}
	}

	if ws != nil {
		if err := ws.ReloadProviders(ctx); err != nil {
			return fmt.Errorf("reload providers after removal: %w", err)
		}
	}
	return nil
}

func expandUserPath(source string) string {
	trimmed := strings.TrimSpace(source)
	if trimmed == "" || strings.Contains(trimmed, "://") {
		return trimmed
	}
	if trimmed == "~" || strings.HasPrefix(trimmed, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if trimmed == "~" {
				return home
			}
			return filepath.Join(home, trimmed[2:])
		}
	}
	return trimmed
}
