package providertemplates

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/providerplugin/manifest"
	providerpresets "github.com/example-git/crux/plugins/provider-presets"
)

// Category groups templates shown in Provider Studio's Quick Setup catalog.
type Category string

const (
	CategoryOfficialAPI Category = "Official Developer APIs"
	CategoryLocalServer Category = "Local LLM Servers"
	CategoryCloudPreset Category = "Cloud OpenAI-Compatible Presets"
)

// TemplateEntry describes one installable ToS-clean provider template or preset.
type TemplateEntry struct {
	ID                string
	PluginID          string
	ProviderID        string
	Name              string
	Summary           string
	Category          Category
	ProtocolLabel     string
	Endpoint          string
	AuthHint          string
	BrandShort        string
	BrandColor        string
	BrandGradA        string
	BrandGradB        string
	DefaultModels     []string
	ModelCount        int
	IsLocalServer     bool
	EmbeddedPresetDir string
}

var (
	catalogOnce    sync.Once
	catalogEntries []TemplateEntry
)

// All returns the ordered list of Official Developer API templates, Local LLM
// Server templates, and the 26 embedded Catwalk OpenAI-compatible presets.
func All() []TemplateEntry {
	catalogOnce.Do(func() {
		entries := make([]TemplateEntry, 0, 40)
		entries = append(entries, officialAPITemplates()...)
		entries = append(entries, localServerTemplates()...)
		entries = append(entries, loadEmbeddedPresets()...)
		catalogEntries = entries
	})
	return slices.Clone(catalogEntries)
}

// Lookup finds one template entry by template ID, provider ID, or plugin ID.
func Lookup(id string) (TemplateEntry, bool) {
	id = strings.TrimSpace(id)
	for _, entry := range All() {
		if entry.ID == id || entry.ProviderID == id || entry.PluginID == id {
			return entry, true
		}
	}
	return TemplateEntry{}, false
}

func officialAPITemplates() []TemplateEntry {
	return []TemplateEntry{
		{
			ID:            "openai-api",
			PluginID:      "crux.template.openai-api",
			ProviderID:    "openai-api",
			Name:          "OpenAI Platform API",
			Summary:       "Official OpenAI Responses API using an OpenAI Platform API key (separate from ChatGPT/Codex OAuth).",
			Category:      CategoryOfficialAPI,
			ProtocolLabel: "openai-responses (SSE)",
			Endpoint:      "https://api.openai.com",
			AuthHint:      "$OPENAI_API_KEY or paste key",
			BrandShort:    "OPENAI",
			BrandColor:    "#74AA9C",
			BrandGradA:    "#10A37F",
			BrandGradB:    "#74AA9C",
			DefaultModels: []string{"gpt-5", "gpt-5-mini", "o3", "o4-mini", "gpt-4.1", "gpt-4.1-mini"},
			ModelCount:    6,
		},
		{
			ID:            "anthropic-api",
			PluginID:      "crux.template.anthropic-api",
			ProviderID:    "anthropic-api",
			Name:          "Anthropic Messages API",
			Summary:       "Official Anthropic Messages API with prompt caching using an Anthropic API key.",
			Category:      CategoryOfficialAPI,
			ProtocolLabel: "anthropic-messages (SSE)",
			Endpoint:      "https://api.anthropic.com",
			AuthHint:      "$ANTHROPIC_API_KEY or paste key",
			BrandShort:    "CLAUDE",
			BrandColor:    "#D97757",
			BrandGradA:    "#A84B2B",
			BrandGradB:    "#F09A7E",
			DefaultModels: []string{"claude-opus-4-6", "claude-sonnet-4-6", "claude-haiku-4-5"},
			ModelCount:    3,
		},
		{
			ID:            "gemini-api",
			PluginID:      "crux.template.gemini-api",
			ProviderID:    "gemini-api",
			Name:          "Google Gemini Developer API",
			Summary:       "Official Gemini Developer API (AI Studio OpenAI-compatible SSE endpoint) using a Gemini API key.",
			Category:      CategoryOfficialAPI,
			ProtocolLabel: "openai-compat (Gemini AI Studio)",
			Endpoint:      "https://generativelanguage.googleapis.com/v1beta/openai",
			AuthHint:      "$GEMINI_API_KEY or paste key",
			BrandShort:    "GEMINI",
			BrandColor:    "#6EA8FE",
			BrandGradA:    "#1A73E8",
			BrandGradB:    "#8AB4F8",
			DefaultModels: []string{"gemini-2.5-pro", "gemini-2.5-flash"},
			ModelCount:    2,
		},
		{
			ID:            "openrouter",
			PluginID:      "crux.template.openrouter",
			ProviderID:    "openrouter",
			Name:          "OpenRouter",
			Summary:       "Multi-provider OpenAI-compatible router supporting Claude, OpenAI, Gemini, DeepSeek, and Qwen.",
			Category:      CategoryOfficialAPI,
			ProtocolLabel: "openai-compat",
			Endpoint:      "https://openrouter.ai/api/v1",
			AuthHint:      "$OPENROUTER_API_KEY or paste key",
			BrandShort:    "ROUTER",
			BrandColor:    "#A78BFA",
			BrandGradA:    "#6D28D9",
			BrandGradB:    "#A78BFA",
			DefaultModels: []string{"anthropic/claude-sonnet-4.6", "openai/gpt-5", "google/gemini-2.5-pro", "deepseek/deepseek-r1", "qwen/qwen3-coder"},
			ModelCount:    5,
		},
	}
}

func localServerTemplates() []TemplateEntry {
	return []TemplateEntry{
		{
			ID:            "ollama",
			PluginID:      "crux.template.ollama",
			ProviderID:    "ollama",
			Name:          "Ollama (Local)",
			Summary:       "Local Ollama OpenAI-compatible server. Automatically discovers installed models via /v1/models.",
			Category:      CategoryLocalServer,
			ProtocolLabel: "openai-compat (localhost)",
			Endpoint:      "http://127.0.0.1:11434/v1",
			AuthHint:      "No key required (localhost)",
			BrandShort:    "OLLAMA",
			BrandColor:    "#E5E7EB",
			BrandGradA:    "#6B7280",
			BrandGradB:    "#F3F4F6",
			DefaultModels: []string{"qwen2.5-coder:32b", "llama3.3:latest"},
			ModelCount:    2,
			IsLocalServer: true,
		},
		{
			ID:            "lmstudio",
			PluginID:      "crux.template.lmstudio",
			ProviderID:    "lmstudio",
			Name:          "LM Studio (Local)",
			Summary:       "Local LM Studio server. Automatically discovers loaded models via /v1/models.",
			Category:      CategoryLocalServer,
			ProtocolLabel: "openai-compat (localhost)",
			Endpoint:      "http://127.0.0.1:1234/v1",
			AuthHint:      "No key required (localhost)",
			BrandShort:    "LMSTD",
			BrandColor:    "#60A5FA",
			BrandGradA:    "#2563EB",
			BrandGradB:    "#93C5FD",
			DefaultModels: []string{"local-model"},
			ModelCount:    1,
			IsLocalServer: true,
		},
		{
			ID:            "vllm",
			PluginID:      "crux.template.vllm",
			ProviderID:    "vllm",
			Name:          "vLLM (Local)",
			Summary:       "Local vLLM OpenAI-compatible server on port 8000 with live /v1/models discovery.",
			Category:      CategoryLocalServer,
			ProtocolLabel: "openai-compat (localhost)",
			Endpoint:      "http://127.0.0.1:8000/v1",
			AuthHint:      "No key required (localhost)",
			BrandShort:    "VLLM",
			BrandColor:    "#FBBF24",
			BrandGradA:    "#D97706",
			BrandGradB:    "#FDE68A",
			DefaultModels: []string{"default"},
			ModelCount:    1,
			IsLocalServer: true,
		},
		{
			ID:            "llamacpp",
			PluginID:      "crux.template.llamacpp",
			ProviderID:    "llamacpp",
			Name:          "llama.cpp Server (Local)",
			Summary:       "Local llama-server OpenAI-compatible endpoint on port 8080 with live /v1/models discovery.",
			Category:      CategoryLocalServer,
			ProtocolLabel: "openai-compat (localhost)",
			Endpoint:      "http://127.0.0.1:8080/v1",
			AuthHint:      "No key required (localhost)",
			BrandShort:    "LLAMA",
			BrandColor:    "#F472B6",
			BrandGradA:    "#DB2777",
			BrandGradB:    "#FBCFE8",
			DefaultModels: []string{"local-gguf"},
			ModelCount:    1,
			IsLocalServer: true,
		},
	}
}

func loadEmbeddedPresets() []TemplateEntry {
	dirs, err := providerpresets.BundleDirs()
	if err != nil {
		return nil
	}
	entries := make([]TemplateEntry, 0, len(dirs))
	for _, dir := range dirs {
		rawManifest, err := fs.ReadFile(providerpresets.FS, path.Join(dir, "manifest.json"))
		if err != nil {
			continue
		}
		pm, err := manifest.DecodePresetStrict(rawManifest)
		if err != nil {
			continue
		}
		var branding manifest.Brand
		if rawBrand, bErr := fs.ReadFile(providerpresets.FS, path.Join(dir, "branding.json")); bErr == nil {
			branding, _ = manifest.DecodeBrandingStrict(rawBrand)
		}
		authHint := "API key"
		if pm.Preset.APIKey != "" {
			authHint = pm.Preset.APIKey + " or paste key"
		}
		previewModels := make([]string, 0, min(5, len(pm.Preset.Models)))
		for i := 0; i < len(pm.Preset.Models) && i < 5; i++ {
			previewModels = append(previewModels, pm.Preset.Models[i].ID)
		}
		entries = append(entries, TemplateEntry{
			ID:                string(pm.Preset.ID),
			PluginID:          pm.ID,
			ProviderID:        string(pm.Preset.ID),
			Name:              pm.Preset.Name,
			Summary:           pm.Description,
			Category:          CategoryCloudPreset,
			ProtocolLabel:     "openai-compat (canonical preset)",
			Endpoint:          pm.Preset.APIEndpoint,
			AuthHint:          authHint,
			BrandShort:        branding.ShortName,
			BrandColor:        branding.Color,
			BrandGradA:        branding.GradientA,
			BrandGradB:        branding.GradientB,
			DefaultModels:     previewModels,
			ModelCount:        len(pm.Preset.Models),
			EmbeddedPresetDir: dir,
		})
	}
	slices.SortFunc(entries, func(a, b TemplateEntry) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return entries
}

// MaterializeTemplate stages a validated bundle directory for entry inside
// destRoot. For local server templates, discoveredModels replaces the fallback
// starter models when non-empty.
func MaterializeTemplate(destRoot string, entry TemplateEntry, discoveredModels []foundation.ModelPreset) (string, error) {
	if entry.EmbeddedPresetDir != "" {
		return providerpresets.MaterializeBundle(destRoot, entry.EmbeddedPresetDir)
	}
	bundleDir := filepath.Join(destRoot, entry.PluginID+".plugin")
	if err := os.MkdirAll(bundleDir, 0o700); err != nil {
		return "", fmt.Errorf("create template staging dir: %w", err)
	}

	var manifestBytes []byte
	var err error
	switch entry.ID {
	case "openai-api":
		manifestBytes, err = marshalStrictManifest(openAIPlatformManifest())
	case "anthropic-api":
		manifestBytes, err = marshalStrictManifest(anthropicPlatformManifest())
	case "gemini-api":
		manifestBytes, err = marshalStrictPreset(geminiDeveloperPresetManifest())
	case "openrouter":
		manifestBytes, err = marshalStrictPreset(openRouterPresetManifest())
	case "ollama", "lmstudio", "vllm", "llamacpp":
		manifestBytes, err = marshalStrictPreset(localServerPresetManifest(entry, discoveredModels))
	default:
		return "", fmt.Errorf("unknown provider template %q", entry.ID)
	}
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "manifest.json"), manifestBytes, 0o600); err != nil {
		return "", fmt.Errorf("write template manifest: %w", err)
	}

	branding := manifest.Branding{
		Brand: manifest.Brand{
			Label:     entry.Name,
			ShortName: entry.BrandShort,
			Color:     entry.BrandColor,
			GradientA: entry.BrandGradA,
			GradientB: entry.BrandGradB,
		},
	}
	brandBytes, err := json.MarshalIndent(branding, "", "  ")
	if err != nil {
		return "", err
	}
	if _, err := manifest.DecodeBrandingStrict(brandBytes); err != nil {
		return "", fmt.Errorf("validate template branding: %w", err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "branding.json"), append(brandBytes, '\n'), 0o600); err != nil {
		return "", fmt.Errorf("write template branding: %w", err)
	}
	return bundleDir, nil
}

func marshalStrictManifest(m manifest.Manifest) ([]byte, error) {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	if _, err := manifest.DecodeStrict(data); err != nil {
		return nil, fmt.Errorf("validate generated provider manifest %q: %w", m.ID, err)
	}
	return data, nil
}

func marshalStrictPreset(p manifest.PresetManifest) ([]byte, error) {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	if _, err := manifest.DecodePresetStrict(data); err != nil {
		return nil, fmt.Errorf("validate generated preset manifest %q: %w", p.ID, err)
	}
	return data, nil
}

func openAIPlatformManifest() manifest.Manifest {
	return manifest.Manifest{
		PluginType:      manifest.PluginTypeProvider,
		ManifestVersion: manifest.Version,
		ID:              "crux.template.openai-api",
		Version:         "1.0.0",
		Name:            "OpenAI Platform API",
		Description:     "Official OpenAI Platform Responses API using a developer API key.",
		Publisher:       manifest.Publisher{ID: "crux.project", Name: "Crux Project"},
		Compatibility: manifest.Compatibility{
			HostAPI:          manifest.VersionBounds{Min: 1, Max: 1},
			RequiredFeatures: []string{"operation.model-catalog-http"},
		},
		Provider: manifest.Provider{
			ID:                "openai-api",
			Name:              "OpenAI Platform API",
			DefaultLargeModel: "gpt-5",
			DefaultSmallModel: "gpt-5-mini",
			LoginOrder:        110,
			AccountOrder:      110,
		},
		Models: []manifest.Model{
			{
				ID: "gpt-5", Name: "GPT-5",
				CostPer1MIn: 1.25, CostPer1MOut: 10.0, CostPer1MInCached: 0.125,
				ContextWindow: 400000, DefaultMaxTokens: 32768,
				Reasoning:  &manifest.Reasoning{Levels: []string{"low", "medium", "high"}, Default: "medium"},
				Modalities: manifest.Modalities{Input: []string{"text", "image"}, Output: []string{"text"}},
			},
			{
				ID: "gpt-5-mini", Name: "GPT-5 Mini",
				CostPer1MIn: 0.25, CostPer1MOut: 2.0, CostPer1MInCached: 0.025,
				ContextWindow: 400000, DefaultMaxTokens: 32768,
				Reasoning:  &manifest.Reasoning{Levels: []string{"low", "medium", "high"}, Default: "medium"},
				Modalities: manifest.Modalities{Input: []string{"text", "image"}, Output: []string{"text"}},
			},
			{
				ID: "o3", Name: "o3",
				CostPer1MIn: 2.0, CostPer1MOut: 8.0, CostPer1MInCached: 0.5,
				ContextWindow: 200000, DefaultMaxTokens: 32768,
				Reasoning:  &manifest.Reasoning{Levels: []string{"low", "medium", "high"}, Default: "medium"},
				Modalities: manifest.Modalities{Input: []string{"text", "image"}, Output: []string{"text"}},
			},
			{
				ID: "o4-mini", Name: "o4-mini",
				CostPer1MIn: 1.1, CostPer1MOut: 4.4, CostPer1MInCached: 0.275,
				ContextWindow: 200000, DefaultMaxTokens: 32768,
				Reasoning:  &manifest.Reasoning{Levels: []string{"low", "medium", "high"}, Default: "medium"},
				Modalities: manifest.Modalities{Input: []string{"text", "image"}, Output: []string{"text"}},
			},
			{
				ID: "gpt-4.1", Name: "GPT-4.1",
				CostPer1MIn: 2.0, CostPer1MOut: 8.0, CostPer1MInCached: 0.5,
				ContextWindow: 1047576, DefaultMaxTokens: 32768,
				Modalities: manifest.Modalities{Input: []string{"text", "image"}, Output: []string{"text"}},
			},
			{
				ID: "gpt-4.1-mini", Name: "GPT-4.1 Mini",
				CostPer1MIn: 0.4, CostPer1MOut: 1.6, CostPer1MInCached: 0.1,
				ContextWindow: 1047576, DefaultMaxTokens: 32768,
				Modalities: manifest.Modalities{Input: []string{"text", "image"}, Output: []string{"text"}},
			},
		},
		Capabilities: manifest.Capabilities{
			Credentials: []manifest.Credential{
				{ID: "key", Kind: "bearer", Audience: []string{"api"}},
			},
			Endpoints: []manifest.Endpoint{
				{
					ID: "api", BaseURL: "https://api.openai.com",
					AllowedSchemes: []string{"https"}, AllowedHosts: []string{"api.openai.com"},
					Override: "same-origin", Credential: "key",
				},
			},
			Operations: []manifest.Operation{
				{
					ID: "responses", Kind: "inference", Protocol: "openai-responses", Transport: "sse",
					Endpoint: "api", Method: "POST", Path: "/v1/responses",
					Retry: defaultRetryPolicy(),
				},
				{
					ID: "catalog", Kind: "model-catalog", Protocol: "generic-json", Transport: "http-json",
					Endpoint: "api", Method: "GET", Path: "/v1/models",
					Headers: []manifest.HeaderRule{
						{
							Operation: "set", Name: "Authorization",
							Value: &manifest.Template{
								Kind: "concat",
								Parts: []manifest.Template{
									{Kind: "literal", Value: "Bearer "},
									{Kind: "credential", Ref: "key"},
								},
							},
						},
					},
				},
			},
			Images: defaultImagePolicy(),
			Errors: defaultErrorMappings(),
		},
		Configuration: emptyObjectConfiguration(),
	}
}

func anthropicPlatformManifest() manifest.Manifest {
	return manifest.Manifest{
		PluginType:      manifest.PluginTypeProvider,
		ManifestVersion: manifest.Version,
		ID:              "crux.template.anthropic-api",
		Version:         "1.0.0",
		Name:            "Anthropic Messages API",
		Description:     "Official Anthropic Messages API with prompt caching using a developer API key.",
		Publisher:       manifest.Publisher{ID: "crux.project", Name: "Crux Project"},
		Compatibility: manifest.Compatibility{
			HostAPI:          manifest.VersionBounds{Min: 1, Max: 1},
			RequiredFeatures: []string{"operation.model-catalog-http"},
		},
		Provider: manifest.Provider{
			ID:                "anthropic-api",
			Name:              "Anthropic Messages API",
			DefaultLargeModel: "claude-sonnet-4-6",
			DefaultSmallModel: "claude-haiku-4-5",
			LoginOrder:        120,
			AccountOrder:      120,
		},
		Models: []manifest.Model{
			{
				ID: "claude-opus-4-6", Name: "Claude Opus 4.6",
				CostPer1MIn: 15.0, CostPer1MOut: 75.0, CostPer1MInCached: 1.5,
				ContextWindow: 200000, DefaultMaxTokens: 16384,
				Reasoning:  &manifest.Reasoning{Levels: []string{"low", "medium", "high"}, Default: "medium"},
				Modalities: manifest.Modalities{Input: []string{"text", "image"}, Output: []string{"text"}},
			},
			{
				ID: "claude-sonnet-4-6", Name: "Claude Sonnet 4.6",
				CostPer1MIn: 3.0, CostPer1MOut: 15.0, CostPer1MInCached: 0.3,
				ContextWindow: 200000, DefaultMaxTokens: 16384,
				Reasoning:  &manifest.Reasoning{Levels: []string{"low", "medium", "high"}, Default: "medium"},
				Modalities: manifest.Modalities{Input: []string{"text", "image"}, Output: []string{"text"}},
			},
			{
				ID: "claude-haiku-4-5", Name: "Claude Haiku 4.5",
				CostPer1MIn: 1.0, CostPer1MOut: 5.0, CostPer1MInCached: 0.1,
				ContextWindow: 200000, DefaultMaxTokens: 8192,
				Modalities: manifest.Modalities{Input: []string{"text", "image"}, Output: []string{"text"}},
			},
		},
		Capabilities: manifest.Capabilities{
			Credentials: []manifest.Credential{
				{ID: "key", Kind: "api-key", Audience: []string{"api"}},
			},
			Endpoints: []manifest.Endpoint{
				{
					ID: "api", BaseURL: "https://api.anthropic.com",
					AllowedSchemes: []string{"https"}, AllowedHosts: []string{"api.anthropic.com"},
					Override: "same-origin", Credential: "key",
				},
			},
			Headers: []manifest.HeaderRule{
				{Operation: "set", Name: "anthropic-version", Value: &manifest.Template{Kind: "literal", Value: "2023-06-01"}},
			},
			Anthropic: &manifest.AnthropicPolicy{
				Efficiency:        &manifest.AnthropicEfficiencyPolicy{PromptCaching: true},
				MaxRequestBytes:   16777216,
				TransformFailure:  "error",
				ReasoningFallback: true,
			},
			Operations: []manifest.Operation{
				{
					ID: "messages", Kind: "inference", Protocol: "anthropic-messages", Transport: "sse",
					Endpoint: "api", Method: "POST", Path: "/v1/messages",
					Retry: defaultRetryPolicy(),
				},
				{
					ID: "catalog", Kind: "model-catalog", Protocol: "generic-json", Transport: "http-json",
					Endpoint: "api", Method: "GET", Path: "/v1/models",
					Headers: []manifest.HeaderRule{
						{Operation: "set", Name: "x-api-key", Value: &manifest.Template{Kind: "credential", Ref: "key"}},
						{Operation: "set", Name: "anthropic-version", Value: &manifest.Template{Kind: "literal", Value: "2023-06-01"}},
					},
				},
			},
			Images: defaultImagePolicy(),
			Errors: defaultErrorMappings(),
		},
		Configuration: emptyObjectConfiguration(),
	}
}

func geminiDeveloperPresetManifest() manifest.PresetManifest {
	return manifest.PresetManifest{
		PluginType:      manifest.PluginTypeProviderPreset,
		ManifestVersion: manifest.Version,
		ID:              "crux.template.gemini-api",
		Version:         "1.0.0",
		Name:            "Google Gemini Developer API Preset",
		Description:     "Official Google Gemini Developer API (AI Studio OpenAI-compatible endpoint) using a Gemini API key.",
		Publisher:       manifest.Publisher{ID: "crux.project", Name: "Crux Project"},
		Compatibility:   manifest.Compatibility{HostAPI: manifest.VersionBounds{Min: 1, Max: 1}},
		Preset: foundation.ProviderPreset{
			Name:                "Google Gemini Developer API",
			ID:                  "gemini-api",
			Type:                foundation.ProviderTypeOpenAICompat,
			APIKey:              "$GEMINI_API_KEY",
			APIEndpoint:         "https://generativelanguage.googleapis.com/v1beta/openai",
			DefaultLargeModelID: "gemini-2.5-pro",
			DefaultSmallModelID: "gemini-2.5-flash",
			Models: []foundation.ModelPreset{
				{
					ID: "gemini-2.5-pro", Name: "Gemini 2.5 Pro",
					CostPer1MIn: 1.25, CostPer1MOut: 10.0, CostPer1MInCached: 0.31,
					ContextWindow: 1048576, DefaultMaxTokens: 65536,
					CanReason: true, ReasoningLevels: []string{"low", "medium", "high"}, DefaultReasoningEffort: "medium",
					SupportsImages: true,
				},
				{
					ID: "gemini-2.5-flash", Name: "Gemini 2.5 Flash",
					CostPer1MIn: 0.15, CostPer1MOut: 0.60, CostPer1MInCached: 0.0375,
					ContextWindow: 1048576, DefaultMaxTokens: 65536,
					CanReason: true, ReasoningLevels: []string{"low", "medium", "high"}, DefaultReasoningEffort: "medium",
					SupportsImages: true,
				},
			},
		},
	}
}

func openRouterPresetManifest() manifest.PresetManifest {
	return manifest.PresetManifest{
		PluginType:      manifest.PluginTypeProviderPreset,
		ManifestVersion: manifest.Version,
		ID:              "crux.template.openrouter",
		Version:         "1.0.0",
		Name:            "OpenRouter Provider Preset",
		Description:     "Official OpenRouter OpenAI-compatible API preset.",
		Publisher:       manifest.Publisher{ID: "crux.project", Name: "Crux Project"},
		Compatibility:   manifest.Compatibility{HostAPI: manifest.VersionBounds{Min: 1, Max: 1}},
		Preset: foundation.ProviderPreset{
			Name:                "OpenRouter",
			ID:                  "openrouter",
			Type:                foundation.ProviderTypeOpenAICompat,
			APIKey:              "$OPENROUTER_API_KEY",
			APIEndpoint:         "https://openrouter.ai/api/v1",
			DefaultLargeModelID: "anthropic/claude-sonnet-4.6",
			DefaultSmallModelID: "qwen/qwen3-coder",
			DefaultHeaders: map[string]string{
				"HTTP-Referer": "https://github.com/example-git/crux",
				"X-Title":      "Crux",
			},
			Models: []foundation.ModelPreset{
				{ID: "anthropic/claude-sonnet-4.6", Name: "Claude Sonnet 4.6", ContextWindow: 200000, DefaultMaxTokens: 16384, SupportsImages: true, CanReason: true},
				{ID: "openai/gpt-5", Name: "GPT-5", ContextWindow: 400000, DefaultMaxTokens: 32768, SupportsImages: true, CanReason: true},
				{ID: "google/gemini-2.5-pro", Name: "Gemini 2.5 Pro", ContextWindow: 1048576, DefaultMaxTokens: 32768, SupportsImages: true, CanReason: true},
				{ID: "deepseek/deepseek-r1", Name: "DeepSeek R1", ContextWindow: 131072, DefaultMaxTokens: 16384, CanReason: true},
				{ID: "qwen/qwen3-coder", Name: "Qwen3 Coder", ContextWindow: 262144, DefaultMaxTokens: 16384},
			},
		},
	}
}

func localServerPresetManifest(entry TemplateEntry, discovered []foundation.ModelPreset) manifest.PresetManifest {
	models := slices.Clone(discovered)
	if len(models) == 0 {
		for _, id := range entry.DefaultModels {
			models = append(models, foundation.ModelPreset{
				ID:               id,
				Name:             id,
				ContextWindow:    131072,
				DefaultMaxTokens: 16384,
			})
		}
	}
	largeID := models[0].ID
	smallID := models[len(models)-1].ID
	return manifest.PresetManifest{
		PluginType:      manifest.PluginTypeProviderPreset,
		ManifestVersion: manifest.Version,
		ID:              entry.PluginID,
		Version:         "1.0.0",
		Name:            entry.Name + " Preset",
		Description:     entry.Summary,
		Publisher:       manifest.Publisher{ID: "crux.project", Name: "Crux Project"},
		Compatibility:   manifest.Compatibility{HostAPI: manifest.VersionBounds{Min: 1, Max: 1}},
		Preset: foundation.ProviderPreset{
			Name:                entry.Name,
			ID:                  foundation.ProviderID(entry.ProviderID),
			Type:                foundation.ProviderTypeOpenAICompat,
			APIEndpoint:         entry.Endpoint,
			DefaultLargeModelID: largeID,
			DefaultSmallModelID: smallID,
			Models:              models,
		},
	}
}

func defaultRetryPolicy() *manifest.RetryPolicy {
	return &manifest.RetryPolicy{
		MaxAttempts:       3,
		InitialDelayMS:    1000,
		MaxDelayMS:        30000,
		Factor:            2,
		Jitter:            true,
		RetryAfter:        true,
		Statuses:          []int{408, 409, 429, 500, 502, 503, 504},
		TransportErrors:   true,
		Authentication:    "never",
		ReplayRequirement: "before-first-event",
	}
}

func defaultImagePolicy() *manifest.ImagePolicy {
	return &manifest.ImagePolicy{
		AcceptedMediaTypes: []string{"image/jpeg", "image/png", "image/webp"},
		MaxSourceBytes:     26214400,
		MaxSidePixels:      2048,
		MaxOutputBytes:     1048576,
		OutputMediaType:    "image/jpeg",
		FlattenAlpha:       "white",
		QualitySteps:       []int{85, 70, 55, 40},
		ResizePercent:      80,
	}
}

func defaultErrorMappings() []manifest.ErrorMapping {
	return []manifest.ErrorMapping{
		{Class: "authentication", Statuses: []int{401, 403}, Title: "Authentication required"},
		{Class: "rate-limit", Statuses: []int{429}, MessagePointer: "/error/message", Retryable: true},
	}
}

func emptyObjectConfiguration() manifest.Configuration {
	return manifest.Configuration{
		Schema: map[string]any{
			"$schema":              "https://json-schema.org/draft/2020-12/schema",
			"type":                 "object",
			"properties":           map[string]any{},
			"additionalProperties": false,
		},
	}
}
