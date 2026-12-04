package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Flockadoo/flockadoo/pkg/logger"
	"go.uber.org/zap"
)

// VLLMClient implements the LLM Client interface for vLLM
type VLLMClient struct {
	baseURL string
	client  *http.Client
	stream  *http.Client
}

// noRedirect hands back the engine's own 3xx. An engine never redirects, and
// following one would fetch whatever address it names and relay the answer.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// NewVLLMClient creates a new vLLM client
func NewVLLMClient(baseURL string, timeout time.Duration) Client {
	logger.Debug("Creating new vLLM client",
		zap.String("base_url", baseURL),
		zap.Duration("timeout", timeout))
	return &VLLMClient{
		baseURL: baseURL,
		client:  &http.Client{Timeout: timeout, CheckRedirect: noRedirect},
		stream:  &http.Client{CheckRedirect: noRedirect},
	}
}

// ListModels lists all available models
func (c *VLLMClient) ListModels(ctx context.Context) (*ListModelsResponse, error) {
	url := fmt.Sprintf("%s/v1/models", c.baseURL)
	logger.Debug("Listing vLLM models", zap.String("url", url))

	// Create request
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		logger.Error("Failed to create request for listing models", zap.Error(err))
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	// Send request
	resp, err := c.client.Do(req)
	if err != nil {
		logger.Error("Failed to send request for listing models", zap.Error(err), zap.String("url", url))
		return nil, fmt.Errorf("list models: %w", wrapRequestErr(err))
	}
	defer func() { _ = resp.Body.Close() }()

	// Check response status
	if resp.StatusCode != http.StatusOK {
		logger.Error("Request failed for listing models",
			zap.Int("status_code", resp.StatusCode),
			zap.String("url", url))
		return nil, fmt.Errorf("list models: %w", wrapHTTPStatusErr(resp.StatusCode))
	}

	// Parse response
	var response ListModelsResponse
	if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
		logger.Error("Failed to parse response for listing models", zap.Error(err))
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}

	logger.Debug("Successfully listed vLLM models",
		zap.Int("model_count", len(response.Models)),
		zap.String("url", url))
	return &response, nil
}

// ForwardRequest forwards a raw request to the vLLM API.
// The caller owns resp.Body and must close it. Bytes are not buffered here so
// stream:true reaches the orchestrator as SSE.
func (c *VLLMClient) ForwardRequest(ctx context.Context, path string, body []byte, stream bool) (*http.Response, error) {
	url := fmt.Sprintf("%s%s", c.baseURL, path)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewBuffer(body))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	// A stream has no client timeout: the relay's deadline and idle watchdog
	// bound it. A plain answer has the non-streaming timeout.
	httpClient := c.client
	if stream {
		httpClient = c.stream
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("forward: %w", wrapRequestErr(err))
	}
	return resp, nil
}

// engineVersionTimeout bounds the version lookup so it never holds up a health report.
const engineVersionTimeout = 3 * time.Second

// EngineVersion asks the running engine for its release.
// vLLM and vLLM Metal: GET /version, {"version":"0.33.0"}.
// llama-server: GET /props, "build_info":"b11770-39da130fc", returned as "b11770".
// Returns "" when the engine does not answer in time or says something unexpected.
func (c *VLLMClient) EngineVersion(ctx context.Context, llamaServer bool) string {
	ctx, cancel := context.WithTimeout(ctx, engineVersionTimeout)
	defer cancel()
	path := "/version"
	if llamaServer {
		path = "/props"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return ""
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var body struct {
		Version   string `json:"version"`
		BuildInfo string `json:"build_info"`
	}
	// /props also carries the chat template and settings; 1 MiB is plenty.
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return ""
	}
	if llamaServer {
		build, _, _ := strings.Cut(strings.TrimSpace(body.BuildInfo), "-")
		if build == "unknown" {
			return ""
		}
		return build
	}
	return strings.TrimSpace(body.Version)
}

// LlamaServerContext reads n_ctx from llama-server GET /props.
// Returns 0 when the endpoint is missing (vLLM).
func (c *VLLMClient) LlamaServerContext(ctx context.Context) (int64, error) {
	url := fmt.Sprintf("%s/props", c.baseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("props: %w", wrapHTTPStatusErr(resp.StatusCode))
	}
	var body struct {
		DefaultGenerationSettings struct {
			NCtx int64 `json:"n_ctx"`
		} `json:"default_generation_settings"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return 0, err
	}
	if body.DefaultGenerationSettings.NCtx <= 0 {
		return 0, nil
	}
	return body.DefaultGenerationSettings.NCtx, nil
}
