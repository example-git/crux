package config

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/example-git/crux/foundation/catalog"
	"github.com/example-git/crux/internal/oauth/codex"
	"github.com/example-git/crux/internal/oauth/useragent"
	"github.com/example-git/crux/internal/providerregistry"
)

func codexCatalogTarget(snapshot RuntimeSnapshot, pc ProviderConfig) string {
	if pc.Owner == nil || pc.AutoDiscoverModels != nil && !*pc.AutoDiscoverModels || !providerHasLiteralOAuthCredential(pc) || pc.APIKey == "" {
		return ""
	}
	reg, ok := snapshot.ProviderRegistrationFor(pc.ID, pc)
	if !ok || reg.Construction != providerregistry.ConstructionCodex || reg.Manifest == nil {
		return ""
	}
	op, err := checkedAPIKeyProbeOperation(snapshot, pc)
	if err != nil || op == nil || op.Method != http.MethodGet || op.Endpoint.FollowRedirects || op.Endpoint.Override != "forbidden" {
		return ""
	}
	endpoint, err := op.ResolveEndpoint("")
	if err != nil || endpoint != "https://chatgpt.com"+op.Path || !slices.Contains(op.Endpoint.AllowedHosts, "chatgpt.com") || !slices.Contains(op.Endpoint.AllowedSchemes, "https") {
		return ""
	}
	for _, cred := range reg.Manifest.Capabilities.Credentials {
		if cred.Kind == "oauth2" && cred.ID == op.Endpoint.Credential && slices.Contains(cred.Audience, op.Endpoint.ID) {
			return endpoint
		}
	}
	return ""
}

type codexCatalogRow struct {
	ID               string   `json:"slug"`
	Name             string   `json:"display_name"`
	Visibility       string   `json:"visibility"`
	Context          int64    `json:"context_window"`
	Output           int64    `json:"max_output_tokens"`
	Inputs           []string `json:"input_modalities"`
	Default          string   `json:"default_reasoning_level"`
	UseResponsesLite *bool    `json:"use_responses_lite"`
	Levels           []struct {
		Effort string `json:"effort"`
	} `json:"supported_reasoning_levels"`
}

// Keep only parsed metadata, never credentials or the catalog's instruction text.
var codexCatalogCache struct {
	sync.Mutex
	key     [32]byte
	expires time.Time
	rows    []codexCatalogRow
}

var codexCatalogID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

func discoverCodexCatalog(ctx context.Context, target string, pc ProviderConfig) []catalog.Model {
	key := sha256.Sum256([]byte(target + "\x00" + pc.APIKey))
	cache := &codexCatalogCache
	cache.Lock()
	rows, fresh := cache.rows, time.Now().Before(cache.expires)
	if cache.key != key {
		rows, fresh = nil, false
	}
	cache.Unlock()
	if !fresh {
		if updated := fetchCodexCatalog(ctx, target, pc.APIKey); len(updated) > 0 {
			rows = updated
			cache.Lock()
			cache.key, cache.rows, cache.expires = key, rows, time.Now().Add(5*time.Minute)
			cache.Unlock()
		}
	}
	return mergeCodexCatalog(pc, rows)
}

func mergeCodexCatalog(pc ProviderConfig, rows []codexCatalogRow) []catalog.Model {
	known := make(map[string]catalog.Model, len(pc.Models))
	for _, model := range pc.Models {
		known[model.ID] = model
	}
	models := make([]catalog.Model, 0, len(rows))
	for _, row := range rows {
		model := known[row.ID]
		model.ID, model.Name = row.ID, row.Name
		model.ContextWindow = row.Context
		if row.Output > 0 {
			model.DefaultMaxTokens = row.Output
		} else if model.DefaultMaxTokens == 0 && len(pc.Models) > 0 {
			model.DefaultMaxTokens = pc.Models[0].DefaultMaxTokens
		}
		model.DefaultMaxTokens = min(model.DefaultMaxTokens, row.Context)
		model.SupportsImages = slices.Contains(row.Inputs, "image")
		model.ReasoningLevels = nil
		for _, level := range row.Levels {
			model.ReasoningLevels = append(model.ReasoningLevels, level.Effort)
		}
		model.CanReason = len(model.ReasoningLevels) > 0
		model.DefaultReasoningEffort = row.Default
		model.UseResponsesLite = clonePointer(cmp.Or(row.UseResponsesLite, model.UseResponsesLite))
		models = append(models, model)
	}
	return models
}

func fetchCodexCatalog(ctx context.Context, target, token string) []codexCatalogRow {
	identity, err := useragent.ResolveCodexIdentity(ctx)
	if err != nil {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target+"?client_version="+url.QueryEscape(identity.Version), nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", "https://chatgpt.com")
	req.Header.Set("User-Agent", identity.UserAgent)
	req.Header.Set("Originator", identity.Originator)
	req.Header.Set("Version", identity.Version)
	if account := codex.AccountID(token); account != "" {
		req.Header.Set("ChatGPT-Account-ID", account)
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	const limit = 8 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	var payload struct {
		Models []codexCatalogRow `json:"models"`
	}
	if err != nil || len(data) > limit || json.Unmarshal(data, &payload) != nil || len(payload.Models) > 512 {
		return nil
	}
	seen := map[string]bool{}
	var rows []codexCatalogRow
	for _, row := range payload.Models {
		if row.Visibility != "list" {
			continue
		}
		if !codexCatalogID.MatchString(row.ID) || seen[row.ID] || row.Context <= 0 || row.Name == "" || len(row.Name) > 256 || len(row.Levels) > 32 {
			return nil
		}
		seen[row.ID] = true
		rows = append(rows, row)
	}
	return rows
}
