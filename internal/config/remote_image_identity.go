package config

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/example-git/crux/internal/providerplugin"
	"github.com/example-git/crux/internal/providerplugin/manifest"
	"github.com/example-git/crux/internal/providertransport/clientidentity"
)

type RemoteImageClientIdentity struct {
	Owner     providerplugin.ImageOwner `json:"owner"`
	Name      string                    `json:"name"`
	Version   string                    `json:"version"`
	UserAgent string                    `json:"user_agent"`
	OS        string                    `json:"os"`
	Arch      string                    `json:"arch"`
}

func selectedImageOwners(images *ImageConfiguration) []providerplugin.ImageOwner {
	owners := map[providerplugin.ImageOwner]bool{}
	if images != nil {
		for _, owner := range images.Preferred {
			owners[owner] = true
		}
		for _, provider := range images.Providers {
			owners[provider.Owner] = true
		}
	}
	result := make([]providerplugin.ImageOwner, 0, len(owners))
	for owner := range owners {
		result = append(result, owner)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Digest != result[j].Digest {
			return result[i].Digest < result[j].Digest
		}
		return result[i].Backend < result[j].Backend
	})
	return result
}

func (s RuntimeSnapshot) validatedCapturedImageBundle(owner providerplugin.ImageOwner) (*manifest.ImageManifest, bool) {
	cfg := s.Config()
	if cfg == nil || cfg.providerScan == nil {
		return nil, false
	}
	transport, ok := cfg.providerScan.bundles[owner.Digest]
	if !ok {
		return nil, false
	}
	bundle, err := providerplugin.ValidateDetachedBundle(transport)
	if err != nil {
		return nil, false
	}
	imageManifest := bundle.Image()
	if imageManifest == nil || bundle.ID() != owner.PluginID || bundle.Version() != owner.Version || bundle.ProviderID() != owner.Backend {
		return nil, false
	}
	return imageManifest, true
}

func (s RuntimeSnapshot) remoteEligibleImages(requirePreparedInputs bool) *ImageConfiguration {
	cfg := s.Config()
	if cfg == nil || cfg.Images == nil {
		return nil
	}
	eligible := map[providerplugin.ImageOwner]bool{}
	reboundProviders := map[string]ImageProviderConfiguration{}
	for _, owner := range selectedImageOwners(cfg.Images) {
		imageManifest, ok := s.validatedCapturedImageBundle(owner)
		if !ok {
			continue
		}
		if s.imageInputs != nil && s.imageInputs.hasFailure(owner) {
			continue
		}
		providerCfg, hasProviderCfg := cfg.Images.Providers[owner.Backend]
		if hasProviderCfg && providerCfg.Owner != owner {
			continue
		}
		okCreds := true
		for _, declaration := range imageManifest.Credentials {
			switch declaration.Source {
			case "environment":
				if s.Getenv(declaration.Environment) == "" {
					okCreds = false
				}
			case "browser":
				if !hasProviderCfg || providerCfg.BrowserProfiles[declaration.ID] == "" {
					okCreds = false
				} else if requirePreparedInputs && (s.imageInputs == nil || !s.imageInputs.hasCookies(imageBrowserKey(owner, declaration.ID))) {
					okCreds = false
				}
			case "provider":
				if !hasProviderCfg {
					okCreds = false
					break
				}
				bound, boundOK := providerCfg.Credentials[declaration.ID]
				if !boundOK || bound.ProviderID != declaration.Provider {
					okCreds = false
				}
			}
			if !okCreds {
				break
			}
		}
		if !okCreds {
			continue
		}
		if hasProviderCfg {
			clonedProvider := providerCfg
			clonedProvider.Configuration = cloneProviderOptions(providerCfg.Configuration)
			clonedProvider.Credentials = maps.Clone(providerCfg.Credentials)
			clonedProvider.BrowserProfiles = maps.Clone(providerCfg.BrowserProfiles)
			for credID, credOwner := range clonedProvider.Credentials {
				if cfg.providerLoadIssue(credOwner.ProviderID) != nil {
					continue
				}
				_, actualOwner, err := s.clientProviderDefinitionRaw(credOwner.ProviderID)
				if err != nil {
					okCreds = false
					break
				}
				if actualOwner != credOwner {
					if actualOwner.ProviderID == credOwner.ProviderID &&
						actualOwner.Construction == credOwner.Construction &&
						actualOwner.AccountNamespace == credOwner.AccountNamespace &&
						actualOwner.ManifestID == credOwner.ManifestID {
						clonedProvider.Credentials[credID] = actualOwner
					} else {
						okCreds = false
						break
					}
				}
			}
			if !okCreds {
				continue
			}
			reboundProviders[owner.Backend] = clonedProvider
		}
		if requirePreparedInputs {
			for name := range imageManifest.ClientIdentities {
				if s.imageInputs == nil || !s.imageInputs.hasIdentity("identity:"+imageBrowserKey(owner, name)) {
					okCreds = false
					break
				}
			}
			if !okCreds {
				continue
			}
		}
		eligible[owner] = true
	}
	if len(eligible) == 0 {
		return nil
	}
	result := &ImageConfiguration{}
	for _, owner := range cfg.Images.Preferred {
		if eligible[owner] {
			result.Preferred = append(result.Preferred, owner)
		}
	}
	for backend, providerCfg := range cfg.Images.Providers {
		if eligible[providerCfg.Owner] {
			if result.Providers == nil {
				result.Providers = make(map[string]ImageProviderConfiguration)
			}
			result.Providers[backend] = reboundProviders[backend]
		}
	}
	if len(result.Preferred) == 0 && len(result.Providers) == 0 {
		return nil
	}
	return result
}

func (s RuntimeSnapshot) prepareImageClientIdentities(ctx context.Context) error {
	if s.Config() == nil {
		return errors.New("image configuration is unavailable")
	}
	owners := selectedImageOwners(s.remoteEligibleImages(false))
	if len(owners) == 0 {
		return nil
	}
	if s.imageInputs == nil {
		return errors.New("client image input capture is unavailable")
	}
	for _, owner := range owners {
		imageManifest, ok := s.validatedCapturedImageBundle(owner)
		if !ok {
			continue
		}
		names := make([]string, 0, len(imageManifest.ClientIdentities))
		for name := range imageManifest.ClientIdentities {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			key := "identity:" + imageBrowserKey(owner, name)
			for {
				if err := ctx.Err(); err != nil {
					return err
				}
				capture := s.imageInputs
				capture.mu.Lock()
				if _, ok := capture.identities[key]; ok {
					capture.mu.Unlock()
					break
				}
				if _, failed := capture.failures[owner]; failed {
					capture.mu.Unlock()
					break
				}
				if done := capture.running[key]; done != nil {
					capture.mu.Unlock()
					select {
					case <-done:
						continue
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				done := make(chan struct{})
				capture.running[key] = done
				capture.mu.Unlock()
				declaration := imageManifest.ClientIdentities[name]
				version, agent, err := clientidentity.ResolveWithEnvironment(ctx, &declaration, s.Environment())
				capture.mu.Lock()
				delete(capture.running, key)
				if err == nil {
					capture.identities[key] = RemoteImageClientIdentity{Owner: owner, Name: name, Version: version, UserAgent: agent, OS: runtime.GOOS, Arch: runtime.GOARCH}
				}
				close(done)
				capture.mu.Unlock()
				if err != nil {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					capture.recordFailure(owner, err.Error())
					slog.Warn("Skipping unavailable client image identity for remote runtime", "backend", owner.Backend, "plugin_id", owner.PluginID, "error", err)
				}
				break
			}
		}
	}
	return nil
}

func (s RuntimeSnapshot) collectedImageClientIdentities() []RemoteImageClientIdentity {
	return s.collectedImageClientIdentitiesFor(s.remoteEligibleImages(true))
}

func (s RuntimeSnapshot) collectedImageClientIdentitiesFor(images *ImageConfiguration) []RemoteImageClientIdentity {
	if s.imageInputs == nil || images == nil {
		return nil
	}
	allowed := map[providerplugin.ImageOwner]bool{}
	for _, owner := range selectedImageOwners(images) {
		allowed[owner] = true
	}
	s.imageInputs.mu.Lock()
	defer s.imageInputs.mu.Unlock()
	keys := make([]string, 0, len(s.imageInputs.identities))
	for key, identity := range s.imageInputs.identities {
		if allowed[identity.Owner] {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	var result []RemoteImageClientIdentity
	for _, key := range keys {
		result = append(result, s.imageInputs.identities[key])
	}
	return result
}

func validateRemoteImageIdentities(proposal RemoteRuntimeProposal, bundles map[string]providerplugin.DetachedBundle) error {
	expected := map[string]manifest.ResolvedClientIdentity{}
	owners := map[string]providerplugin.ImageOwner{}
	for _, owner := range selectedImageOwners(proposal.Images) {
		bundle, ok := bundles[owner.Digest]
		if !ok || bundle.Image() == nil {
			return errors.New("client image identity bundle is unavailable")
		}
		for name, declaration := range bundle.Image().ClientIdentities {
			key := imageBrowserKey(owner, name)
			expected[key] = declaration
			owners[key] = owner
		}
	}
	if len(proposal.ImageClientIdentities) != len(expected) {
		return errors.New("client image identities do not match selected declarations")
	}
	seen := map[string]bool{}
	for _, identity := range proposal.ImageClientIdentities {
		key := imageBrowserKey(identity.Owner, identity.Name)
		declaration, ok := expected[key]
		if !ok || seen[key] || identity.Owner != owners[key] {
			return errors.New("invalid or repeated client image identity")
		}
		seen[key] = true
		pattern, err := regexp.Compile(declaration.VersionPattern)
		if err != nil || len(identity.Version) > 256 || strings.ContainsAny(identity.Version, "\r\n\x00") || !pattern.MatchString(identity.Version) || len(identity.UserAgent) > 2048 || strings.ContainsAny(identity.UserAgent, "\r\n\x00") {
			return errors.New("invalid captured image client identity")
		}
		for _, part := range []string{identity.OS, identity.Arch} {
			if part == "" || len(part) > 32 || strings.IndexFunc(part, func(r rune) bool { return r != '_' && (r < 'a' || r > 'z') && (r < '0' || r > '9') }) >= 0 {
				return errors.New("invalid captured image client platform")
			}
		}
		if strings.NewReplacer("{version}", identity.Version, "{os}", identity.OS, "{arch}", identity.Arch).Replace(declaration.UserAgentFormat) != identity.UserAgent {
			return errors.New("captured image identity does not match declared format")
		}
	}
	return nil
}

func (s RuntimeSnapshot) ClientImageIdentities(owner providerplugin.ImageOwner) (map[string]any, error) {
	if err := s.RuntimeRevocation(); err != nil {
		return nil, err
	}
	bundle, handled, err := s.ClientImageBundle(owner)
	if err != nil {
		return nil, err
	}
	if !handled {
		return nil, errors.New("client image identity authority is unavailable")
	}
	result := map[string]any{}
	for _, identity := range s.clientRuntime.proposal.ImageClientIdentities {
		if identity.Owner == owner {
			result[identity.Name] = map[string]any{"version": identity.Version, "user_agent": identity.UserAgent}
		}
	}
	if len(result) != len(bundle.Manifest.ClientIdentities) {
		return nil, errors.New("captured client image identities are incomplete")
	}
	return result, nil
}
