package providertemplates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/example-git/crux/foundation"
)

const (
	modelProbeTimeout  = 3 * time.Second
	modelProbeMaxBytes = 2 << 20
)

// ProbeOpenAICompatModels queries GET <baseURL>/models on a local or remote
// OpenAI-compatible server and returns discovered model presets.
func ProbeOpenAICompatModels(ctx context.Context, baseURL, apiKey string) ([]foundation.ModelPreset, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		return nil, errors.New("base URL is required to probe models")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, fmt.Errorf("invalid base URL %q", baseURL)
	}
	endpoint := trimmed + "/models"

	probeCtx, cancel := context.WithTimeout(ctx, modelProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if key := strings.TrimSpace(apiKey); key != "" && !strings.HasPrefix(key, "$") {
		req.Header.Set("Authorization", "Bearer "+key)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("GET %s returned HTTP %d", endpoint, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, modelProbeMaxBytes))
	if err != nil {
		return nil, err
	}

	var payload struct {
		Data []struct {
			ID            string `json:"id"`
			ContextLength int64  `json:"context_length"`
		} `json:"data"`
		Models []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode /models response: %w", err)
	}

	seen := make(map[string]struct{})
	var models []foundation.ModelPreset
	addModel := func(id string, ctxLen int64) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, exists := seen[id]; exists {
			return
		}
		seen[id] = struct{}{}
		if ctxLen < 4096 {
			ctxLen = 131072
		}
		maxOut := min(int64(16384), ctxLen/2)
		if maxOut < 1024 {
			maxOut = min(int64(1024), ctxLen)
		}
		models = append(models, foundation.ModelPreset{
			ID:               id,
			Name:             id,
			ContextWindow:    ctxLen,
			DefaultMaxTokens: maxOut,
		})
	}
	for _, entry := range payload.Data {
		addModel(entry.ID, entry.ContextLength)
	}
	if len(models) == 0 {
		for _, entry := range payload.Models {
			id := entry.ID
			if id == "" {
				id = entry.Name
			}
			addModel(id, 0)
		}
	}
	slices.SortFunc(models, func(a, b foundation.ModelPreset) int {
		return strings.Compare(strings.ToLower(a.ID), strings.ToLower(b.ID))
	})
	if len(models) == 0 {
		return nil, errors.New("server returned no models")
	}
	return models, nil
}
