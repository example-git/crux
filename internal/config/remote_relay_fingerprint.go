package config

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"sync"

	"github.com/example-git/crux/internal/env"
	"github.com/example-git/crux/internal/providerregistry"
)

const (
	AuthKindAPIKey       = "api_key"
	AuthKindOAuthAccount = "oauth_account"
	AuthKindOAuthToken   = "oauth_token"
	AuthKindConfig       = "config"
	AuthKindNone         = "none"
)

var (
	relayFingerprintMu       sync.Mutex
	relayFingerprintKeys     = map[string][]byte{}
	relayProcessFallbackOnce sync.Once
	relayProcessFallbackKey  []byte
)

func clientRelayFingerprintKey(stateDir string) []byte {
	relayFingerprintMu.Lock()
	defer relayFingerprintMu.Unlock()
	if stateDir != "" {
		clean := filepath.Clean(stateDir)
		if key, ok := relayFingerprintKeys[clean]; ok && len(key) == sha256.Size {
			return key
		}
		keyPath := filepath.Join(clean, "credential-fingerprint.key")
		if data, err := os.ReadFile(keyPath); err == nil && len(data) == sha256.Size {
			key := append([]byte(nil), data...)
			relayFingerprintKeys[clean] = key
			return key
		}
		if err := os.MkdirAll(clean, 0o700); err == nil {
			key := make([]byte, sha256.Size)
			if _, err := rand.Read(key); err == nil {
				tmpPath := keyPath + ".tmp"
				if err := os.WriteFile(tmpPath, key, 0o600); err == nil {
					if err := os.Rename(tmpPath, keyPath); err == nil {
						relayFingerprintKeys[clean] = key
						return key
					}
					_ = os.Remove(tmpPath)
				}
			}
		}
	}
	relayProcessFallbackOnce.Do(func() {
		relayProcessFallbackKey = make([]byte, sha256.Size)
		_, _ = rand.Read(relayProcessFallbackKey)
	})
	return relayProcessFallbackKey
}

// RelayAPIKeyCredentialID returns a non-reversible, client-salted HMAC-SHA256
// fingerprint of a provider's resolved API key and any secret manifest
// configuration properties. It changes whenever a credential is rotated or
// edited without exposing the underlying secret to remote receivers.
func RelayAPIKeyCredentialID(owner providerregistry.RegistrationOwner, resolvedKey string, secretConfig map[string]any) string {
	return relayAPIKeyCredentialIDForDir(GlobalWorkspaceDir(), owner, resolvedKey, secretConfig)
}

func relayAPIKeyCredentialIDForDir(stateDir string, owner providerregistry.RegistrationOwner, resolvedKey string, secretConfig map[string]any) string {
	key := clientRelayFingerprintKey(stateDir)
	payload, err := json.Marshal(struct {
		Owner        providerregistry.RegistrationOwner `json:"owner"`
		APIKey       string                             `json:"api_key"`
		SecretConfig map[string]any                     `json:"secret_config,omitempty"`
	}{
		Owner:        owner,
		APIKey:       resolvedKey,
		SecretConfig: secretConfig,
	})
	if err != nil {
		return ""
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}

func relayStateDirForSnapshot(snapshot RuntimeSnapshot) string {
	if snapshot.environment != nil {
		return globalWorkspaceDirFromEnvironment(snapshot.environment)
	}
	return globalWorkspaceDirFromEnvironment(env.New())
}

// stripSecretProviderConfiguration returns a shallow-cloned ProviderConfig with
// all manifest-declared secret credential properties removed from Configuration,
// alongside the extracted secret values for local HMAC fingerprinting.
func stripSecretProviderConfiguration(snapshot RuntimeSnapshot, id string, cfg ProviderConfig) (ProviderConfig, map[string]any) {
	if len(cfg.Configuration) == 0 {
		return cfg, nil
	}
	registration, ok := snapshot.ProviderRegistrationFor(id, cfg)
	if !ok || registration.Manifest == nil {
		return cfg, nil
	}
	var secretConfig map[string]any
	var cleaned map[string]any
	for _, credential := range registration.Manifest.Capabilities.Credentials {
		if credential.ConfigProperty == "" || credential.Kind == "none" {
			continue
		}
		val, exists := cfg.Configuration[credential.ConfigProperty]
		if !exists {
			continue
		}
		if cleaned == nil {
			cleaned = maps.Clone(cfg.Configuration)
		}
		if secretConfig == nil {
			secretConfig = make(map[string]any)
		}
		secretConfig[credential.ConfigProperty] = val
		delete(cleaned, credential.ConfigProperty)
	}
	if cleaned != nil {
		cfg.Configuration = cleaned
	}
	return cfg, secretConfig
}
