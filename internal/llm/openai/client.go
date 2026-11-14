package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/x-thooh/thooh/internal/llm"
	"github.com/x-thooh/thooh/internal/llm/retry"
	"github.com/x-thooh/thooh/internal/logx"
)

const defaultEndpoint = "https://api.openai.com/v1/responses"
const apiKeyURL = "https://platform.openai.com/api-keys"

// Client talks to the OpenAI Responses API using API-key authentication.
type Client struct {
	APIKey     string
	Endpoint   string
	HTTP       *http.Client
	MaxRetries int           // default: 4
	BaseDelay  time.Duration // default: 500ms
}

// New constructs a Client from the OPENAI_API_KEY environment variable.
func New() (*Client, error) { return NewWithBaseURL("") }

// NewWithBaseURL constructs a Client against OpenAI or an OpenAI-compatible
// gateway. A baseURL of "" targets OpenAI itself and requires OPENAI_API_KEY.
// Any other baseURL names a gateway root (…/v1) or its Responses endpoint;
// gateways are often local and unauthenticated, so the key is optional there.
// When it is absent, no Authorization header is sent (see Models).
func NewWithBaseURL(baseURL string) (*Client, error) {
	var key string
	if strings.TrimSpace(baseURL) == "" {
		var err error
		key, err = llm.APIKeyFromEnv("OPENAI_API_KEY", apiKeyURL)
		if err != nil {
			return nil, err
		}
	} else {
		key = strings.TrimSpace(os.Getenv("OPENAI_API_KEY"))
	}
	endpoint, err := EndpointFor(baseURL)
	if err != nil {
		return nil, err
	}
	return &Client{
		APIKey:     key,
		Endpoint:   endpoint,
		HTTP:       retry.NewHTTPClient(),
		MaxRetries: 4,
		BaseDelay:  500 * time.Millisecond,
	}, nil
}

// EndpointFor resolves the Responses endpoint for a gateway base URL, returning
// OpenAI's own endpoint when baseURL is empty. The base may name the mount
// (http://host:3425/v1), the root (http://host), or the endpoint itself
// (http://host/v1/responses); all three reach the same place.
func EndpointFor(baseURL string) (string, error) {
	if strings.TrimSpace(baseURL) == "" {
		return defaultEndpoint, nil
	}
	return gatewayURL(baseURL, "responses")
}

// gatewayURL appends one path segment to a gateway base URL, filling in the
// conventional /v1 mount when the base carries no path.
func gatewayURL(baseURL, segment string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("openai_base_url %q: %w", baseURL, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("openai_base_url %q: expected an http(s) URL", baseURL)
	}
	// A base that already names the Responses endpoint is accepted by
	// EndpointFor; strip it here so the sibling path (/models) still resolves.
	u.Path = strings.TrimSuffix(u.Path, "/responses")
	if u.Path == "" {
		u.Path = "/v1"
	}
	u.Path = u.Path + "/" + segment
	return u.String(), nil
}

// Name reports the provider name used in config and error messages.
func (c *Client) Name() string { return "openai" }

// Complete sends one request and returns the parsed response.
func (c *Client) Complete(ctx context.Context, req llm.Request) (*llm.Response, error) {
	model := req.Model
	if model == "" {
		model = DefaultModel
	}
	apiReq := buildAPIRequest(req, model, false, "", false)
	body, err := json.Marshal(apiReq)
	if err != nil {
		return nil, err
	}
	logx.Debug("provider request",
		"provider", c.Name(),
		"model", model,
		"messages", len(req.Messages),
		"tools", len(req.Tools),
		"payload", logx.PayloadValue(string(body)),
	)

	result, err := retry.Do(ctx, retry.Options{Provider: c.Name(), ErrorLabel: "openai", MaxRetries: c.MaxRetries, BaseDelay: c.BaseDelay}, func(ctx context.Context) (retry.AttemptResult, error) {
		raw, status, retryAfter, err := c.doRequest(ctx, body)
		return retry.AttemptResult{Body: raw, Status: status, RetryAfter: retryAfter}, err
	})
	if err != nil {
		return nil, err
	}
	raw, status := result.Body, result.Status
	if status >= 400 {
		logx.Debug("provider client error",
			"provider", c.Name(),
			"status", status,
			"body", logx.PayloadValue(string(raw)),
		)
		return nil, llm.NewHTTPError("openai", status, raw)
	}

	var out apiResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode: %w (body: %s)", err, string(raw))
	}
	logx.Debug("provider response",
		"provider", c.Name(),
		"status", status,
		"response", logx.PayloadValue(string(raw)),
		"items", len(out.Output),
	)
	return toResponse(out)
}

// doRequest issues one POST and returns the body, status, and any Retry-After
// hint from the response header.
func (c *Client) doRequest(ctx context.Context, body []byte) ([]byte, int, retry.RetryAfter, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(ctx, "POST", c.Endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, 0, retry.Absent(), err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	// An unauthenticated local gateway gets no Authorization header at all;
	// sending "Bearer " is worse than sending nothing.
	if c.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)
	}

	resp, err := c.HTTP.Do(httpReq)
	if err != nil {
		return nil, 0, retry.Absent(), err
	}
	// Propagate the read error. Discarding it turns a cancelled request into an
	// apparently successful empty body, which then surfaces as a confusing
	// decode failure instead of the cancellation that actually happened.
	raw, err := retry.ReadAllIdle(resp.Body, cancel)
	return raw, resp.StatusCode, retry.ParseRetryAfterHeader(resp.Header.Get("Retry-After"), time.Now()), err
}
