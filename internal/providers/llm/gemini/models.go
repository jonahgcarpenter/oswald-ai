package gemini

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
)

// ListModels fetches the provider's /v1beta/models listing.
func (c *Client) ListModels(ctx context.Context) ([]llm.ModelEntry, error) {
	base := strings.TrimSuffix(strings.TrimSuffix(strings.TrimRight(c.BaseURL, "/"), "/v1beta"), "/v1")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1beta/models", nil)
	if err != nil {
		return nil, err
	}
	if c.APIKey != "" {
		req.Header.Set("x-goog-api-key", c.APIKey)
	}
	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("gemini models request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &llm.ChatHTTPError{StatusCode: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("read gemini models: %w", err)
	}
	var payload struct {
		Models []struct {
			Name            string `json:"name"`
			InputTokenLimit int    `json:"inputTokenLimit"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode gemini models: %w", err)
	}
	entries := make([]llm.ModelEntry, 0, len(payload.Models))
	for _, item := range payload.Models {
		id := strings.TrimPrefix(strings.TrimSpace(item.Name), "models/")
		if id != "" {
			entries = append(entries, llm.ModelEntry{ID: id, Window: item.InputTokenLimit})
		}
	}
	return entries, nil
}
