package google

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/owainlewis/neo/internal/llm"
	"github.com/owainlewis/neo/internal/llm/retry"
	"github.com/owainlewis/neo/internal/logx"
)

const (
	DefaultEndpoint = "https://generativelanguage.googleapis.com/v1beta/models"
	DefaultModel    = "gemini-3.5-flash"
	apiKeyURL       = "https://aistudio.google.com/app/apikey"
)

// Client talks to Google's Gemini GenerateContent API.
type Client struct {
	APIKey     string
	Endpoint   string
	HTTP       *http.Client
	MaxRetries int
	BaseDelay  time.Duration
}

// New constructs a Gemini provider from GOOGLE_API_KEY.
func New() (*Client, error) {
	key, err := llm.APIKeyFromEnv("GOOGLE_API_KEY", apiKeyURL)
	if err != nil {
		return nil, err
	}
	return &Client{
		APIKey:     key,
		Endpoint:   DefaultEndpoint,
		HTTP:       retry.NewHTTPClient(),
		MaxRetries: 4,
		BaseDelay:  500 * time.Millisecond,
	}, nil
}

// Name reports the provider name used in config and error messages.
func (c *Client) Name() string { return "google" }

// Complete sends one request and returns the parsed response.
func (c *Client) Complete(ctx context.Context, req llm.Request) (*llm.Response, error) {
	model := req.Model
	if model == "" {
		model = DefaultModel
	}
	if err := validateRequest(req); err != nil {
		return nil, err
	}
	apiReq := buildRequest(req)
	body, err := json.Marshal(apiReq)
	if err != nil {
		return nil, err
	}
	logx.Debug("provider request", "provider", c.Name(), "model", model, "messages", len(req.Messages), "tools", len(req.Tools), "payload", logx.PayloadValue(string(body)))

	result, err := retry.Do(ctx, retry.Options{
		Provider:   c.Name(),
		ErrorLabel: "google",
		MaxRetries: c.MaxRetries,
		BaseDelay:  c.BaseDelay,
		Retryable: func(status int) bool {
			return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500
		},
	}, func(ctx context.Context) (retry.AttemptResult, error) {
		raw, status, retryAfter, err := c.doRequest(ctx, model, body)
		return retry.AttemptResult{Body: raw, Status: status, RetryAfter: retryAfter}, err
	})
	if err != nil {
		return nil, err
	}
	raw, status := result.Body, result.Status
	if status >= 400 {
		return nil, llm.NewHTTPError("google", status, raw)
	}
	var out response
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode: %w (body: %s)", err, string(raw))
	}
	logx.Debug("provider response", "provider", c.Name(), "status", status, "response", logx.PayloadValue(string(raw)), "candidates", len(out.Candidates))
	return toLLMResponse(out)
}

func validateRequest(req llm.Request) error {
	supportedImages := map[string]bool{
		"image/png":  true,
		"image/jpeg": true,
		"image/webp": true,
		"image/heic": true,
		"image/heif": true,
	}
	for _, message := range req.Messages {
		for _, block := range message.Content {
			if block.Type != "image" || block.Source == nil || block.Source.Data == "" {
				continue
			}
			if block.Source.Type != "" && block.Source.Type != "base64" {
				return fmt.Errorf("google: unsupported image source type %q", block.Source.Type)
			}
			if !supportedImages[block.Source.MediaType] {
				return fmt.Errorf("google: unsupported image media type %q", block.Source.MediaType)
			}
		}
	}
	return nil
}

func (c *Client) doRequest(ctx context.Context, model string, body []byte) ([]byte, int, retry.RetryAfter, error) {
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = retry.NewHTTPClient()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	endpoint := strings.TrimRight(c.Endpoint, "/") + "/" + url.PathEscape(model) + ":generateContent"
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, 0, retry.Absent(), err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, 0, retry.Absent(), err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-goog-api-key", c.APIKey)
	resp, err := httpClient.Do(httpReq)
	if err != nil {
		return nil, 0, retry.Absent(), err
	}
	raw, err := retry.ReadAllIdle(resp.Body, cancel)
	if err != nil {
		return nil, resp.StatusCode, retry.Absent(), fmt.Errorf("read response body: %w", err)
	}
	return raw, resp.StatusCode, retry.ParseRetryAfterHeader(resp.Header.Get("Retry-After"), time.Now()), nil
}
