package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

// Model is one entry of a gateway's model catalogue.
type Model struct {
	ID          string
	Name        string
	Description string
}

// Models lists what an OpenAI-compatible gateway serves at <base>/models. A
// gateway's catalogue changes without notice and rarely contains OpenAI's own
// model ids, so callers should prefer this over the built-in list. Results are
// sorted by id for a stable picker order. httpClient may be nil.
func Models(ctx context.Context, httpClient *http.Client, baseURL string) ([]Model, error) {
	if strings.TrimSpace(baseURL) == "" {
		return nil, fmt.Errorf("openai models: no gateway base url configured")
	}
	endpoint, err := gatewayURL(baseURL, "models")
	if err != nil {
		return nil, err
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("openai models: %w", err)
	}
	if key := strings.TrimSpace(os.Getenv("OPENAI_API_KEY")); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("openai models: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("openai models: unexpected status %s", resp.Status)
	}

	var payload struct {
		Data []struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			DisplayName string `json:"display_name"`
			Description string `json:"description"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("openai models: decode: %w", err)
	}

	models := make([]Model, 0, len(payload.Data))
	for _, entry := range payload.Data {
		if entry.ID == "" {
			continue
		}
		name := entry.Name
		if name == "" {
			name = entry.DisplayName
		}
		if name == "" {
			name = entry.ID
		}
		models = append(models, Model{ID: entry.ID, Name: name, Description: entry.Description})
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("openai models: %s served no models", endpoint)
	}
	sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
	return models, nil
}
