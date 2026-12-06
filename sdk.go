package sdk

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"
)

// Client represents the SDK client interface
type Client interface {
	WithAuthToken(token string) Client
	WithTools(tools *[]ChatCompletionTool) Client
	WithOptions(options *CreateChatCompletionRequest) Client
	WithHeaders(headers map[string]string) Client
	WithHeader(name, value string) Client
	WithMiddlewareOptions(options *MiddlewareOptions) Client
	ListModels(ctx context.Context, include ...ListModelsParamsInclude) (*ListModelsResponse, error)
	ListProviderModels(ctx context.Context, provider Provider, include ...ListModelsParamsInclude) (*ListModelsResponse, error)
	ListModelsWithParams(ctx context.Context, params ListModelsParams) (*ListModelsResponse, error)
	MCPJSONRPC(ctx context.Context, request MCPJSONRPCRequest) (*MCPJSONRPCResponse, error)
	GetMCPProtectedResourceMetadata(ctx context.Context) (*OAuthProtectedResourceMetadata, error)
	GenerateContent(ctx context.Context, provider Provider, model string, messages []Message) (*CreateChatCompletionResponse, error)
	GenerateContentStream(ctx context.Context, provider Provider, model string, messages []Message) (<-chan SSEvent, error)
	CreateMessage(ctx context.Context, provider Provider, request CreateMessagesRequest) (*MessagesResponse, error)
	CreateMessageStream(ctx context.Context, provider Provider, request CreateMessagesRequest) (<-chan SSEvent, error)
	CreateImage(ctx context.Context, provider Provider, request CreateImageRequest) (*ImagesResponse, error)
	CreateDecision(ctx context.Context, provider Provider, request CreateDecisionRequest) (*Decision, error)
	CreateImageEdit(ctx context.Context, provider Provider, request CreateImageEditMultipartBody) (*ImagesResponse, error)
	CreateSpeech(ctx context.Context, provider Provider, request CreateSpeechRequest) ([]byte, error)
	CreateTranscription(ctx context.Context, provider Provider, request CreateTranscriptionRequest) (*CreateTranscriptionResponseVerboseJSON, error)
	CreateSFX(ctx context.Context, provider Provider, request CreateSFXRequest) ([]byte, error)
	CreateMusic(ctx context.Context, provider Provider, request CreateMusicRequest) ([]byte, error)
	CreateVideo(ctx context.Context, provider Provider, request CreateVideoRequest) (*VideoJob, error)
	RetrieveVideo(ctx context.Context, provider Provider, videoID string) (*VideoJob, error)
	DownloadVideoContent(ctx context.Context, provider Provider, videoID string) ([]byte, error)
	HealthCheck(ctx context.Context) error
}

// RateLimitError is returned for a 429 whose Retry-After exceeds the retry
// policy's maximum backoff: a quota wall rather than a transient spike, so
// retrying is pointless and the caller gets the upstream message and the wait.
type RateLimitError struct {
	StatusCode int
	Message    string
	RetryAfter time.Duration
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("rate limited: %s (retry after %s)", e.Message, e.RetryAfter.Round(time.Second))
}

// quotaWall reports whether resp is a 429 that asks the client to wait longer
// than the retry policy would ever back off.
func quotaWall(resp *response, config *RetryConfig) (time.Duration, bool) {
	if resp == nil || resp.StatusCode() != http.StatusTooManyRequests || config.MaxBackoffSec <= 0 {
		return 0, false
	}
	delay, ok := parseRetryAfter(resp.Header().Get("Retry-After"))
	if !ok || delay <= time.Duration(config.MaxBackoffSec)*time.Second {
		return 0, false
	}
	return delay, true
}

// readErrorMessage drains the error response body and returns the message of
// an {"error": ...} envelope, or the raw body when it is not one.
func readErrorMessage(resp *response) string {
	body := resp.Body()
	if raw := resp.RawBody(); raw != nil {
		body, _ = io.ReadAll(raw)
		closeRawBody(resp)
	}
	if message, ok := errorEnvelopeMessage(body); ok {
		return message
	}
	return strings.TrimSpace(string(body))
}

// errorEnvelopeMessage returns the message of a gateway `{"error": "..."}`
// body, and whether the body was such an envelope.
func errorEnvelopeMessage(body []byte) (string, bool) {
	var errorResp Error
	if err := json.Unmarshal(body, &errorResp); err == nil && errorResp.Error != nil {
		return *errorResp.Error, true
	}
	return "", false
}

// statusError builds the error for a non-2xx response, preferring the
// gateway's `{"error": "..."}` message over the raw body.
func statusError(what string, statusCode int, body []byte) error {
	if message, ok := errorEnvelopeMessage(body); ok {
		return fmt.Errorf("API error: %s (status code: %d)", message, statusCode)
	}
	return rawBodyError(what, statusCode, body)
}

// rawBodyError reports a non-2xx response that carries no recognized error envelope.
func rawBodyError(what string, statusCode int, body []byte) error {
	errMsg := fmt.Sprintf("%s request failed with status: %d", what, statusCode)
	if len(body) > 0 {
		errMsg = fmt.Sprintf("%s, response body: %s", errMsg, string(body))
	}
	return fmt.Errorf("%s", errMsg)
}

// isRetryableError determines if an error should trigger a retry
func isRetryableError(err error) bool {
	if err == nil {
		return false
	}

	if netErr, ok := err.(net.Error); ok {
		if netErr.Timeout() {
			return true
		}
	}

	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) {
		return true
	}

	if opErr, ok := err.(*net.OpError); ok {
		if opErr.Op == "dial" || opErr.Op == "read" {
			return true
		}
	}

	if _, ok := err.(*net.DNSError); ok {
		return true
	}

	if err == context.DeadlineExceeded {
		return true
	}

	errStr := err.Error()
	return strings.Contains(errStr, "connection refused") ||
		strings.Contains(errStr, "connection reset") ||
		strings.Contains(errStr, "timeout") ||
		strings.Contains(errStr, "EOF") ||
		strings.Contains(errStr, "timeout awaiting response headers")
}

// isRetryableStatusCode determines if an HTTP status code should trigger a retry
func isRetryableStatusCode(statusCode int, config *RetryConfig) bool {
	if len(config.RetryableStatusCodes) > 0 {
		for _, code := range config.RetryableStatusCodes {
			if statusCode == code {
				return true
			}
		}
		return false
	}

	switch statusCode {
	case
		http.StatusRequestTimeout,      // 408
		http.StatusTooManyRequests,     // 429
		http.StatusInternalServerError, // 500
		http.StatusBadGateway,          // 502
		http.StatusServiceUnavailable,  // 503
		http.StatusGatewayTimeout:      // 504
		return true
	default:
		return false
	}
}

// calculateBackoff calculates the backoff delay for exponential backoff
func calculateBackoff(attempt int, config *RetryConfig) time.Duration {
	if attempt == 0 {
		return 0
	}

	backoff := float64(config.InitialBackoffSec) * math.Pow(float64(config.BackoffMultiplier), float64(attempt-1))

	if backoff > float64(config.MaxBackoffSec) {
		backoff = float64(config.MaxBackoffSec)
	}

	return time.Duration(backoff) * time.Second
}

// getDefaultRetryConfig returns the default retry configuration
func getDefaultRetryConfig() *RetryConfig {
	return &RetryConfig{
		Enabled:           true,
		MaxAttempts:       3,
		InitialBackoffSec: 2,
		MaxBackoffSec:     30,
		BackoffMultiplier: 2,
	}
}

// clientImpl represents the concrete implementation of the SDK client
type clientImpl struct {
	baseURL     string       // Base URL of the Inference Gateway API
	http        *http.Client // HTTP client for making requests
	headers     http.Header  // Headers sent with every request
	token       string       // Authentication token
	tools       *[]ChatCompletionTool
	options     *CreateChatCompletionRequest // Custom request options
	retryConfig *RetryConfig                 // Retry configuration
}

// NewClient creates a new SDK client with the specified options.
//
// Example:
//
//	client := sdk.NewClient(&sdk.ClientOptions{
//		BaseURL: "http://localhost:8080/v1",
//		APIKey: "your-api-key",
//		Timeout: 30 * time.Second,
//		Tools: nil,
//		Headers: map[string]string{
//			"X-Custom-Header": "custom-value",
//			"User-Agent": "my-app/1.0",
//		},
//	})
func NewClient(options *ClientOptions) Client {
	client := &http.Client{Timeout: options.Timeout}
	if options.Transport != nil {
		client.Transport = options.Transport
	}

	headers := http.Header{}
	if options.APIKey != "" {
		headers.Set("Authorization", "Bearer "+options.APIKey)
	}
	for name, value := range options.Headers {
		headers.Set(name, value)
	}

	retryConfig := options.RetryConfig
	if retryConfig == nil {
		retryConfig = getDefaultRetryConfig()
	}

	return &clientImpl{
		baseURL:     options.BaseURL,
		http:        client,
		headers:     headers,
		token:       options.APIKey,
		tools:       options.Tools,
		options:     nil,
		retryConfig: retryConfig,
	}
}

// response is the subset of an HTTP response the SDK inspects. For buffered
// requests body holds the full payload and raw is nil; for streaming
// requests raw is the still-open body and body is nil.
type response struct {
	status int
	header http.Header
	body   []byte
	raw    io.ReadCloser
}

func (r *response) StatusCode() int     { return r.status }
func (r *response) IsError() bool       { return r.status > 399 }
func (r *response) Header() http.Header { return r.header }
func (r *response) Body() []byte        { return r.body }
func (r *response) RawBody() io.ReadCloser {
	return r.raw
}

// do sends one request. A non-nil body is JSON-encoded unless it is an
// io.Reader, in which case contentType must be set by the caller.
func (c *clientImpl) do(ctx context.Context, method, endpoint string, query map[string]string, body any, contentType string, stream bool, extraHeaders ...http.Header) (*response, error) {
	if len(query) > 0 {
		values := url.Values{}
		for k, v := range query {
			values.Set(k, v)
		}
		sep := "?"
		if strings.Contains(endpoint, "?") {
			sep = "&"
		}
		endpoint += sep + values.Encode()
	}

	var reader io.Reader
	switch b := body.(type) {
	case nil:
	case io.Reader:
		reader = b
	default:
		data, err := json.Marshal(b)
		if err != nil {
			return nil, fmt.Errorf("failed to encode request: %w", err)
		}
		reader = bytes.NewReader(data)
		contentType = "application/json"
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return nil, err
	}
	for name, values := range c.headers {
		req.Header[name] = append([]string(nil), values...)
	}
	for _, headers := range extraHeaders {
		for name, values := range headers {
			req.Header[name] = append([]string(nil), values...)
		}
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}

	out := &response{status: resp.StatusCode, header: resp.Header}
	if stream {
		out.raw = resp.Body
		return out, nil
	}

	defer func() { _ = resp.Body.Close() }()
	out.body, err = io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}
	return out, nil
}

// decode parses a buffered JSON response body into out.
func decode(resp *response, out any) error {
	if err := json.Unmarshal(resp.Body(), out); err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	}
	return nil
}

// parseRetryAfter parses the Retry-After header and returns the delay duration
// The header can be either a delay in seconds or an HTTP-date
func parseRetryAfter(retryAfter string) (time.Duration, bool) {
	if retryAfter == "" {
		return 0, false
	}

	if seconds, err := time.ParseDuration(retryAfter + "s"); err == nil {
		return seconds, true
	}

	if retryTime, err := http.ParseTime(retryAfter); err == nil {
		delay := time.Until(retryTime)
		if delay > 0 {
			return delay, true
		}
	}

	return 0, false
}

// executeWithRetry executes an HTTP request with retry logic
func (c *clientImpl) executeWithRetry(ctx context.Context, request func() (*response, error)) (*response, error) {
	if !c.retryConfig.Enabled || c.retryConfig.MaxAttempts < 1 {
		return request()
	}

	var lastErr error
	var resp *response

	for attempt := 0; attempt < c.retryConfig.MaxAttempts; attempt++ {
		if attempt > 0 {
			var delay time.Duration

			if resp != nil && resp.StatusCode() == 429 {
				if retryAfterDelay, ok := parseRetryAfter(resp.Header().Get("Retry-After")); ok {
					delay = retryAfterDelay
				} else {
					delay = calculateBackoff(attempt, c.retryConfig)
				}
			} else {
				delay = calculateBackoff(attempt, c.retryConfig)
			}

			if c.retryConfig.OnRetry != nil {
				c.retryConfig.OnRetry(attempt, lastErr, delay)
			}

			select {
			case <-ctx.Done():
				if lastErr != nil {
					return resp, fmt.Errorf("%w (cancelled while retrying: %w)", lastErr, ctx.Err())
				}
				return resp, ctx.Err()
			case <-time.After(delay):
			}
		}

		resp, lastErr = request()

		if lastErr == nil {
			if !resp.IsError() || !isRetryableStatusCode(resp.StatusCode(), c.retryConfig) {
				return resp, nil
			}
			if wait, ok := quotaWall(resp, c.retryConfig); ok {
				return nil, &RateLimitError{StatusCode: resp.StatusCode(), Message: readErrorMessage(resp), RetryAfter: wait}
			}
			lastErr = fmt.Errorf("HTTP %d: %s", resp.StatusCode(), readErrorMessage(resp))
		}

		if !isRetryableError(lastErr) && (resp == nil || !isRetryableStatusCode(resp.StatusCode(), c.retryConfig)) {
			break
		}

		if ctx.Err() != nil {
			return resp, lastErr
		}
	}

	return resp, lastErr
}

// WithAuthToken sets the authentication token for the client.
//
// Example:
//
//	client := sdk.NewClient(&sdk.ClientOptions{
//		BaseURL: "http://localhost:8080/v1",
//	})
//	client = client.WithAuthToken("your-auth-token")
//	resp, err := client.ListModels(ctx)
func (c *clientImpl) WithAuthToken(token string) Client {
	c.token = token
	c.headers.Set("Authorization", "Bearer "+token)
	return c
}

// WithTools sets the tools for the client.
//
// Example:
//
//	client := sdk.NewClient(&sdk.ClientOptions{
//		BaseURL: "http://localhost:8080/v1",
//	})
//	tools := []sdk.ChatCompletionTool{
//		{
//			Type:     sdk.Function,
//			Function: sdk.FunctionObject{
//				Name:        "get_current_weather",
//				Description: new("Get the current weather in a given location"),
//				Parameters: &sdk.FunctionParameters{
//					"type": "object",
//					"properties": map[string]any{
//						"location": map[string]any{
//							"type":        "string",
//							"description": "The city and state, e.g. San Francisco, CA",
//						},
//						"unit": map[string]any{
//							"type":        "string",
//							"enum":        []string{"celsius", "fahrenheit"},
//							"description": "The temperature unit to use",
//						},
//					},
//					"required": []string{"location"},
//				},
//			},
//		},
//	}
//	resp, err = client.WithTools(&tools).GenerateContent(ctx, sdk.Openai, "gpt-4o", messages)
func (c *clientImpl) WithTools(tools *[]ChatCompletionTool) Client {
	c.tools = tools
	return c
}

// WithOptions sets custom request options for subsequent API calls.
//
// Example:
//
//	client := sdk.NewClient(&sdk.ClientOptions{
//		BaseURL: "http://localhost:8080/v1",
//	})
//
//	// Set reasoning format for subsequent requests
//	reasoningFormat := "parsed"
//	options := &sdk.CreateChatCompletionRequest{
//		ReasoningFormat: &reasoningFormat,
//	}
//
//	// Use the options in a request
//	response, err := client.WithOptions(options).GenerateContent(
//		ctx,
//		sdk.Anthropic,
//		"anthropic/claude-3-opus-20240229",
//		messages,
//	)
//
// Notes:
//   - For GenerateContent calls, Stream will always be set to false regardless of options
//   - For GenerateContentStream calls, Stream will always be set to true regardless of options
//   - Model and Messages set through options take precedence, the values passed to the
//     actual method calls are only used as a fallback when the option is empty
//   - Options will persist for all future calls until cleared with WithOptions(nil)
func (c *clientImpl) WithOptions(options *CreateChatCompletionRequest) Client {
	c.options = options
	return c
}

// WithHeaders sets custom headers for the client.
//
// Example:
//
//	client := sdk.NewClient(&sdk.ClientOptions{
//		BaseURL: "http://localhost:8080/v1",
//	})
//	headers := map[string]string{
//		"X-Custom-Header": "value",
//	}
//	client = client.WithHeaders(headers)
//	resp, err := client.ListModels(ctx)
func (c *clientImpl) WithHeaders(headers map[string]string) Client {
	for name, value := range headers {
		c.headers.Set(name, value)
	}
	return c
}

// WithHeader sets a single custom header for the client.
//
// Example:
//
//	client := sdk.NewClient(&sdk.ClientOptions{
//		BaseURL: "http://localhost:8080/v1",
//	})
//	client = client.WithHeader("X-Custom-Header", "value")
//	resp, err := client.ListModels(ctx)
func (c *clientImpl) WithHeader(name, value string) Client {
	c.headers.Set(name, value)
	return c
}

// WithMiddlewareOptions sets middleware control options for subsequent API calls.
//
// Example:
//
//	client := sdk.NewClient(&sdk.ClientOptions{
//		BaseURL: "http://localhost:8080/v1",
//	})
//	middlewareOpts := &sdk.MiddlewareOptions{
//		SkipMCP: true,
//	}
//	resp, err := client.WithMiddlewareOptions(middlewareOpts).GenerateContent(ctx, provider, model, messages)
//
// Note: The gateway reads X-MCP-Bypass and skips MCP middleware processing.
// DirectProvider also sets X-Direct-Provider, but the gateway currently
// ignores that header, so the option has no effect.
func (c *clientImpl) WithMiddlewareOptions(options *MiddlewareOptions) Client {
	if options == nil {
		return c
	}

	if options.SkipMCP {
		c.headers.Set("X-MCP-Bypass", "true")
	} else {
		c.headers.Del("X-MCP-Bypass")
	}

	if options.DirectProvider {
		c.headers.Set("X-Direct-Provider", "true")
	} else {
		c.headers.Del("X-Direct-Provider")
	}

	return c
}

// ListModels returns all available language models from all providers.
//
// Example:
//
//	client := sdk.NewClient(&sdk.ClientOptions{
//		BaseURL: "http://localhost:8080/v1",
//	})
//	ctx := context.Background()
//	models, err := client.ListModels(ctx)
//	if err != nil {
//	    log.Fatalf("Error listing models: %v", err)
//	}
//	fmt.Printf("Available models: %+v\n", models)
//
// Optional include parameters request additional per-model metadata, e.g.
// models with context window sizes:
//
//	models, err := client.ListModels(ctx, sdk.ListModelsParamsIncludeContextWindow)
func (c *clientImpl) ListModels(ctx context.Context, include ...ListModelsParamsInclude) (*ListModelsResponse, error) {
	return c.ListModelsWithParams(ctx, ListModelsParams{Include: &include})
}

// ListProviderModels returns all available language models for a specific provider.
//
// Example:
//
//	client := sdk.NewClient(&sdk.ClientOptions{
//		BaseURL: "http://localhost:8080/v1",
//	})
//	ctx := context.Background()
//	resp, err := client.ListProviderModels(ctx, sdk.Ollama)
//	if err != nil {
//	    log.Fatalf("Error listing models: %v", err)
//	}
//	fmt.Printf("Provider: %s", *resp.Provider)
//	fmt.Printf("Available models: %+v\n", resp.Data)
//
// Optional include parameters request additional per-model metadata, e.g.
// models with context window sizes:
//
//	resp, err := client.ListProviderModels(ctx, sdk.Ollama, sdk.ListModelsParamsIncludeContextWindow)
func (c *clientImpl) ListProviderModels(ctx context.Context, provider Provider, include ...ListModelsParamsInclude) (*ListModelsResponse, error) {
	return c.ListModelsWithParams(ctx, ListModelsParams{Provider: &provider, Include: &include})
}

// ListModelsWithParams lists models matching every set field of params, so a
// client discovers what the gateway serves instead of probing gated routes.
//
// Example - the models that transcribe:
//
//	audio, text := []sdk.Modality{sdk.ModalityAudio}, []sdk.Modality{sdk.ModalityText}
//	resp, err := client.ListModelsWithParams(ctx, sdk.ListModelsParams{InputModalities: &audio, OutputModalities: &text})
func (c *clientImpl) ListModelsWithParams(ctx context.Context, params ListModelsParams) (*ListModelsResponse, error) {
	resp, err := c.executeWithRetry(ctx, func() (*response, error) {
		query := map[string]string{}
		if params.Provider != nil {
			query["provider"] = string(*params.Provider)
		}
		setJoinedQuery(query, "include", params.Include)
		setJoinedQuery(query, "input_modalities", params.InputModalities)
		setJoinedQuery(query, "output_modalities", params.OutputModalities)
		return c.do(ctx, http.MethodGet, fmt.Sprintf("%s/models", c.baseURL), query, nil, "", false)
	})

	return jsonResult[ListModelsResponse](resp, err, "models")
}

// MCPProtocolVersion is the MCP protocol version spoken by the gateway's
// JSON-RPC endpoint.
const MCPProtocolVersion = "2026-07-28"

// rootURL strips the API version suffix from the base URL: the MCP JSON-RPC
// endpoint and its OAuth metadata document live at the root, not under /v1.
func (c *clientImpl) rootURL() string {
	return strings.TrimSuffix(strings.TrimSuffix(c.baseURL, "/"), "/v1")
}

// encodeMCPName returns the Mcp-Name header value for a tool name, using the
// `=?base64?<value>?=` encoding for names that are not plain ASCII.
func encodeMCPName(name string) string {
	for _, r := range name {
		if r < 0x20 || r > 0x7e {
			return "=?base64?" + base64.StdEncoding.EncodeToString([]byte(name)) + "?="
		}
	}

	return name
}

// MCPJSONRPC sends a JSON-RPC 2.0 request to the gateway's MCP endpoint
// (POST /mcp) and returns the response envelope. The required MCP headers are
// derived from the request, and the `_meta` object every method needs is
// filled in when params don't already carry one.
//
// JSON-RPC level failures are returned in the envelope's Error field, not as a
// Go error. A notification (a request without an id) returns (nil, nil).
//
// Example:
//
//	req, _ := sdk.NewMCPJSONRPCRequest(1, sdk.ToolsList, nil)
//	resp, err := client.MCPJSONRPC(ctx, req)
func (c *clientImpl) MCPJSONRPC(ctx context.Context, request MCPJSONRPCRequest) (*MCPJSONRPCResponse, error) {
	if request.Jsonrpc == "" {
		request.Jsonrpc = MCPJSONRPCRequestJsonrpcN20
	}

	params := map[string]any{}
	if request.Params != nil {
		for key, value := range *request.Params {
			params[key] = value
		}
	}
	if _, ok := params["_meta"]; !ok {
		params["_meta"] = map[string]any{
			"io.modelcontextprotocol/protocolVersion": MCPProtocolVersion,
			"io.modelcontextprotocol/clientInfo": map[string]any{
				"name":    "inference-gateway-sdk-go",
				"version": "unknown",
			},
			"io.modelcontextprotocol/clientCapabilities": map[string]any{},
		}
	}
	request.Params = &params

	headers := http.Header{}
	headers.Set("MCP-Protocol-Version", MCPProtocolVersion)
	headers.Set("Mcp-Method", string(request.Method))
	if request.Method == ToolsCall {
		name, ok := params["name"].(string)
		if !ok || name == "" {
			return nil, fmt.Errorf("tools/call requires a string params.name")
		}
		headers.Set("Mcp-Name", encodeMCPName(name))
	}

	resp, err := c.executeWithRetry(ctx, func() (*response, error) {
		return c.do(ctx, http.MethodPost, c.rootURL()+"/mcp", nil, request, "", false, headers)
	})
	if err != nil {
		return nil, err
	}

	if resp.StatusCode() == http.StatusAccepted {
		return nil, nil
	}

	var result MCPJSONRPCResponse
	if jsonErr := json.Unmarshal(resp.Body(), &result); jsonErr == nil && result.Jsonrpc != "" {
		return &result, nil
	}

	if err := apiError(resp, nil, "MCP JSON-RPC"); err != nil {
		return nil, err
	}

	return nil, fmt.Errorf("failed to parse response: not a JSON-RPC envelope: %s", string(resp.Body()))
}

// GetMCPProtectedResourceMetadata fetches the OAuth 2.0 Protected Resource
// Metadata (RFC 9728) the gateway publishes for its MCP endpoint, which tells
// a client which authorization server mints tokens for it. Served without
// authentication; 404 unless gateway auth and the MCP endpoint are enabled.
func (c *clientImpl) GetMCPProtectedResourceMetadata(ctx context.Context) (*OAuthProtectedResourceMetadata, error) {
	resp, err := c.executeWithRetry(ctx, func() (*response, error) {
		return c.do(ctx, http.MethodGet, c.rootURL()+"/.well-known/oauth-protected-resource/mcp", nil, nil, "", false)
	})

	return jsonResult[OAuthProtectedResourceMetadata](resp, err, "OAuth protected resource metadata")
}

// GenerateContent generates content using the specified provider and model.
//
// Example:
//
//	client := sdk.NewClient(&sdk.ClientOptions{
//		BaseURL: "http://localhost:8080/v1",
//	})
//	ctx := context.Background()
//	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
//	defer cancel()
//
//	response, err := client.GenerateContent(
//	    ctx,
//	    sdk.Ollama,
//	    "llama2",
//	    []sdk.Message{
//	        {
//	            Role:    sdk.System,
//	            Content: sdk.NewMessageContent("You are a helpful assistant."),
//	        },
//	        {
//	            Role:    sdk.User,
//	            Content: sdk.NewMessageContent("What is Go?"),
//	        },
//	    },
//	)
//	if err != nil {
//	    log.Fatalf("Error generating content: %v", err)
//	}
//	text, _ := response.Choices[0].Message.Content.AsMessageContent0()
//	fmt.Printf("Generated content: %s\n", text)
func (c *clientImpl) GenerateContent(ctx context.Context, provider Provider, model string, messages []Message) (*CreateChatCompletionResponse, error) {
	request := c.chatCompletionRequest(model, messages)
	request.Stream = boolPtr(false)

	queryParams := make(map[string]string)
	if provider != "" {
		queryParams["provider"] = string(provider)
	}

	resp, err := c.executeWithRetry(ctx, func() (*response, error) {
		return c.do(ctx, http.MethodPost, fmt.Sprintf("%s/chat/completions", c.baseURL), queryParams, request, "", false)
	})

	return jsonResult[CreateChatCompletionResponse](resp, err, "chat completion")
}

// GenerateContentStream generates content using streaming mode and returns a channel of events.
//
// Example:
//
//	client := sdk.NewClient(&sdk.ClientOptions{
//		BaseURL: "http://localhost:8080/v1",
//	})
//	ctx := context.Background()
//	events, err := client.GenerateContentStream(
//		ctx,
//		sdk.Ollama,
//		"llama2",
//		[]sdk.Message{
//			{Role: sdk.System, Content: sdk.NewMessageContent("You are a helpful assistant.")},
//			{Role: sdk.User, Content: sdk.NewMessageContent("What is Go?")},
//		},
//	)
//	if err != nil {
//		log.Fatalf("Error: %v", err)
//	}
//
//	for event := range events {
//		// A nil Event is a read error; Data holds {"error": "..."}
//		if event.Event == nil {
//			var errResp struct {
//				Error string `json:"error"`
//			}
//			if err := json.Unmarshal(*event.Data, &errResp); err != nil {
//				log.Printf("Error parsing error: %v", err)
//				continue
//			}
//			log.Printf("Error: %s", errResp.Error)
//			continue
//		}
//
//		switch *event.Event {
//		case sdk.ContentDelta:
//			var streamResponse sdk.CreateChatCompletionStreamResponse
//			if err := json.Unmarshal(*event.Data, &streamResponse); err != nil {
//				log.Printf("Error parsing stream response: %v", err)
//				continue
//			}
//
//			for _, choice := range streamResponse.Choices {
//				if choice.Delta.Content != nil {
//					log.Printf("Content: %s", *choice.Delta.Content)
//				}
//			}
//		case sdk.StreamEnd:
//			log.Println("Stream ended")
//		}
//	}
func (c *clientImpl) GenerateContentStream(ctx context.Context, provider Provider, model string, messages []Message) (<-chan SSEvent, error) {
	request := c.chatCompletionRequest(model, messages)
	request.Stream = boolPtr(true)

	queryParams := make(map[string]string)
	if provider != "" {
		queryParams["provider"] = string(provider)
	}

	resp, err := c.executeWithRetry(ctx, func() (*response, error) {
		return c.do(ctx, http.MethodPost, fmt.Sprintf("%s/chat/completions", c.baseURL), queryParams, request, "", true)
	})

	return startSSEStream(ctx, resp, err, func(statusCode int, body []byte) error {
		return statusError("stream", statusCode, body)
	})
}

// chatCompletionRequest builds a chat request from model, messages and the client tools.
// When WithOptions was used, those options win and only empty Model, Messages and Tools
// are backfilled. Callers set Stream themselves.
func (c *clientImpl) chatCompletionRequest(model string, messages []Message) CreateChatCompletionRequest {
	if c.options == nil {
		return CreateChatCompletionRequest{Model: model, Messages: messages, Tools: c.tools}
	}

	request := *c.options
	if request.Model == "" {
		request.Model = model
	}
	if len(request.Messages) == 0 {
		request.Messages = messages
	}
	if request.Tools == nil {
		request.Tools = c.tools
	}
	return request
}

// startSSEStream turns a streaming response into an event channel read by a goroutine.
// On every error path it returns an already closed channel, so callers ranging over it exit.
// apiErr builds the error for a non-2xx response from its status code and body.
func startSSEStream(ctx context.Context, resp *response, err error, apiErr func(statusCode int, body []byte) error) (<-chan SSEvent, error) {
	eventChan := make(chan SSEvent, 100)

	if err != nil {
		close(eventChan)
		return eventChan, err
	}

	if resp.IsError() {
		close(eventChan)

		body, readErr := io.ReadAll(resp.RawBody())
		closeRawBody(resp)

		if readErr != nil {
			return eventChan, errors.Join(apiErr(resp.StatusCode(), body), fmt.Errorf("failed to read error response body: %w", readErr))
		}
		return eventChan, apiErr(resp.StatusCode(), body)
	}

	rawBody := resp.RawBody()
	if rawBody == nil {
		close(eventChan)
		return eventChan, fmt.Errorf("empty response body")
	}

	go readSSEStream(ctx, rawBody, eventChan)

	return eventChan, nil
}

// readSSEStream reads `data: ` lines off an SSE body, emits ContentDelta
// events, and closes the channel on `[DONE]`, EOF, or read error.
func readSSEStream(ctx context.Context, rawBody io.ReadCloser, eventChan chan SSEvent) {
	defer close(eventChan)

	defer func() {
		_ = rawBody.Close()
	}()

	send := func(ev SSEvent) bool {
		select {
		case eventChan <- ev:
			return true
		case <-ctx.Done():
			return false
		}
	}

	reader := bufio.NewReader(rawBody)

	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			if err != io.EOF {
				message := err.Error()
				errorData, _ := json.Marshal(Error{Error: &message})
				send(SSEvent{
					Event: nil,
					Data:  &errorData,
				})
			}
			return
		}

		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		if !strings.HasPrefix(line, "data: ") {
			continue
		}

		data := strings.TrimPrefix(line, "data: ")

		if data == "[DONE]" {
			streamEnd := StreamEnd
			send(SSEvent{
				Event: &streamEnd,
			})
			return
		}

		contentDelta := ContentDelta
		dataBytes := []byte(data)
		if !send(SSEvent{
			Event: &contentDelta,
			Data:  &dataBytes,
		}) {
			return
		}
	}
}

// CreateMessage creates a message using the Anthropic-compatible Messages API.
// Not every provider implements it; unsupported providers return an error —
// use GenerateContent for those.
//
// Example:
//
//	client := sdk.NewClient(&sdk.ClientOptions{
//		BaseURL: "http://localhost:8080/v1",
//	})
//	var content sdk.MessagesMessage_Content
//	_ = content.FromMessagesMessageContent0("What is Go?")
//	response, err := client.CreateMessage(ctx, sdk.Anthropic, sdk.CreateMessagesRequest{
//		Model:     "claude-sonnet-5",
//		MaxTokens: 1024,
//		Messages:  []sdk.MessagesMessage{{Role: sdk.MessagesMessageRoleUser, Content: content}},
//	})
func (c *clientImpl) CreateMessage(ctx context.Context, provider Provider, request CreateMessagesRequest) (*MessagesResponse, error) {
	request.Stream = boolPtr(false)

	queryParams := make(map[string]string)
	if provider != "" {
		queryParams["provider"] = string(provider)
	}

	resp, err := c.executeWithRetry(ctx, func() (*response, error) {
		return c.do(ctx, http.MethodPost, fmt.Sprintf("%s/messages", c.baseURL), queryParams, request, "", false)
	})

	if err != nil {
		return nil, err
	}

	if resp.IsError() {
		return nil, messagesAPIError(resp.StatusCode(), resp.Body())
	}

	var result MessagesResponse
	if err := decode(resp, &result); err != nil {
		return nil, err
	}

	return &result, nil
}

// CreateMessageStream creates a message using the Anthropic-compatible Messages
// API in streaming mode. Each ContentDelta event's Data is a JSON-serialized
// MessagesStreamEvent; the channel closes when the stream ends.
func (c *clientImpl) CreateMessageStream(ctx context.Context, provider Provider, request CreateMessagesRequest) (<-chan SSEvent, error) {
	request.Stream = boolPtr(true)

	queryParams := make(map[string]string)
	if provider != "" {
		queryParams["provider"] = string(provider)
	}

	resp, err := c.executeWithRetry(ctx, func() (*response, error) {
		return c.do(ctx, http.MethodPost, fmt.Sprintf("%s/messages", c.baseURL), queryParams, request, "", true)
	})

	return startSSEStream(ctx, resp, err, messagesAPIError)
}

// CreateImage generates an image using the OpenAI-compatible Images API.
// Not every provider implements it; unsupported providers return a 400 error.
//
// Example:
//
//	client := sdk.NewClient(&sdk.ClientOptions{
//		BaseURL: "http://localhost:8080/v1",
//	})
//	ctx := context.Background()
//	response, err := client.CreateImage(ctx, sdk.Openai, sdk.CreateImageRequest{
//		Prompt: "A cute cat",
//	})
func (c *clientImpl) CreateImage(ctx context.Context, provider Provider, request CreateImageRequest) (*ImagesResponse, error) {
	queryParams := make(map[string]string)
	if provider != "" {
		queryParams["provider"] = string(provider)
	}

	resp, err := c.executeWithRetry(ctx, func() (*response, error) {
		return c.do(ctx, http.MethodPost, fmt.Sprintf("%s/images/generations", c.baseURL), queryParams, request, "", false)
	})

	return imagesResult(resp, err)
}

// CreateDecision asks structured questions over shared evidence via the
// OpenAI Decisions API relay (`/decisions`). Not every provider implements
// it; unsupported providers return a 400 error.
func (c *clientImpl) CreateDecision(ctx context.Context, provider Provider, request CreateDecisionRequest) (*Decision, error) {
	queryParams := make(map[string]string)
	if provider != "" {
		queryParams["provider"] = string(provider)
	}

	resp, err := c.executeWithRetry(ctx, func() (*response, error) {
		return c.do(ctx, http.MethodPost, fmt.Sprintf("%s/decisions", c.baseURL), queryParams, request, "", false)
	})

	return jsonResult[Decision](resp, err, "decision")
}

// CreateImageEdit edits an image using the OpenAI-compatible Images API
// (`/images/edits`, multipart/form-data). Build file fields with
// openapi_types.File.InitFromBytes. Not every provider implements it;
// unsupported providers return a 400 error.
func (c *clientImpl) CreateImageEdit(ctx context.Context, provider Provider, request CreateImageEditMultipartBody) (*ImagesResponse, error) {
	files := map[string][]openapi_types.File{"image": {request.Image}}
	if request.Mask != nil {
		files["mask"] = []openapi_types.File{*request.Mask}
	}

	fields := map[string]string{"prompt": request.Prompt}
	if request.Model != nil {
		fields["model"] = *request.Model
	}
	if request.N != nil {
		fields["n"] = strconv.Itoa(*request.N)
	}
	if request.Quality != nil {
		fields["quality"] = string(*request.Quality)
	}
	if request.ResponseFormat != nil {
		fields["response_format"] = string(*request.ResponseFormat)
	}
	if request.Size != nil {
		fields["size"] = string(*request.Size)
	}

	return imagesResult(c.postMultipart(ctx, provider, "/images/edits", fields, files))
}

// providerQuery renders the optional ?provider= query parameter.
func providerQuery(provider Provider) map[string]string {
	if provider == "" {
		return nil
	}
	return map[string]string{"provider": string(provider)}
}

// postMultipart posts a multipart/form-data request to the given path. Each
// file under a field becomes its own part, so array fields repeat the name.
func (c *clientImpl) postMultipart(ctx context.Context, provider Provider, path string, fields map[string]string, files map[string][]openapi_types.File) (*response, error) {
	return c.executeWithRetry(ctx, func() (*response, error) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for name, value := range fields {
			if err := mw.WriteField(name, value); err != nil {
				return nil, err
			}
		}
		if err := writeFormFiles(mw, files); err != nil {
			return nil, err
		}
		if err := mw.Close(); err != nil {
			return nil, err
		}
		return c.do(ctx, http.MethodPost, c.baseURL+path, providerQuery(provider), &buf, mw.FormDataContentType(), false)
	})
}

// writeFormFiles adds one multipart part per file, repeating the field name
// for array fields.
func writeFormFiles(mw *multipart.Writer, files map[string][]openapi_types.File) error {
	for field, fieldFiles := range files {
		for _, file := range fieldFiles {
			data, err := file.Bytes()
			if err != nil {
				return fmt.Errorf("failed to read %s file: %w", field, err)
			}
			part, err := mw.CreateFormFile(field, file.Filename())
			if err != nil {
				return err
			}
			if _, err := part.Write(data); err != nil {
				return err
			}
		}
	}
	return nil
}

// apiError returns the transport error, or an error built from a non-2xx
// response (preferring the gateway's `{"error": "..."}` body). Nil on success.
func apiError(resp *response, err error, what string) error {
	if err != nil {
		return err
	}

	if !resp.IsError() {
		return nil
	}

	return statusError(what, resp.StatusCode(), resp.Body())
}

// jsonResult decodes a successful response body into T.
func jsonResult[T any](resp *response, err error, what string) (*T, error) {
	if err := apiError(resp, err, what); err != nil {
		return nil, err
	}

	var result T
	if err := decode(resp, &result); err != nil {
		return nil, err
	}

	return &result, nil
}

// imagesResult turns a response from an Images API endpoint into an
// ImagesResponse or an error.
func imagesResult(resp *response, err error) (*ImagesResponse, error) {
	return jsonResult[ImagesResponse](resp, err, "image")
}

// rawBytes sends a request and returns the raw response body, for endpoints
// that answer with binary media instead of JSON.
func (c *clientImpl) rawBytes(ctx context.Context, method, path string, provider Provider, body any, what string) ([]byte, error) {
	resp, err := c.executeWithRetry(ctx, func() (*response, error) {
		return c.do(ctx, method, c.baseURL+path, providerQuery(provider), body, "", false)
	})

	if err := apiError(resp, err, what); err != nil {
		return nil, err
	}

	return resp.Body(), nil
}

// CreateSpeech generates speech audio from text using the OpenAI-compatible
// Audio API (`/audio/speech`). Returns the raw audio bytes in the requested
// `response_format` (mp3 by default). Not every provider implements it;
// unsupported providers return a 400 error.
//
// Example:
//
//	client := sdk.NewClient(&sdk.ClientOptions{
//	    BaseURL: "http://localhost:8080/v1",
//	})
//	ctx := context.Background()
//	audio, err := client.CreateSpeech(ctx, sdk.Openai, sdk.CreateSpeechRequest{
//	    Model: "gpt-4o-mini-tts",
//	    Input: "What is Go?",
//	    Voice: "alloy",
//	})
//	if err != nil {
//	    log.Fatalf("Error generating speech: %v", err)
//	}
//	_ = os.WriteFile("speech.mp3", audio, 0o644)
func (c *clientImpl) CreateSpeech(ctx context.Context, provider Provider, request CreateSpeechRequest) ([]byte, error) {
	return c.rawBytes(ctx, http.MethodPost, "/audio/speech", provider, request, "speech")
}

// CreateTranscription transcribes an audio file using the OpenAI-compatible
// Audio API (`/audio/transcriptions`, multipart/form-data). Build `File` with
// openapi_types.File.InitFromBytes. `json` and `verbose_json` responses are
// decoded into the result, and `text`, `srt` and `vtt` land in its Text field.
// A 503 means the local engine is still downloading - retry after the delay.
func (c *clientImpl) CreateTranscription(ctx context.Context, provider Provider, request CreateTranscriptionRequest) (*CreateTranscriptionResponseVerboseJSON, error) {
	files := map[string][]openapi_types.File{"file": {request.File}}

	fields := map[string]string{"model": request.Model}
	if request.Language != nil {
		fields["language"] = *request.Language
	}
	if request.Prompt != nil {
		fields["prompt"] = *request.Prompt
	}
	if request.ResponseFormat != nil {
		fields["response_format"] = string(*request.ResponseFormat)
	}
	if request.Temperature != nil {
		fields["temperature"] = strconv.FormatFloat(float64(*request.Temperature), 'f', -1, 32)
	}

	resp, err := c.executeWithRetry(ctx, func() (*response, error) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for name, value := range fields {
			if err := mw.WriteField(name, value); err != nil {
				return nil, err
			}
		}
		if request.TimestampGranularities != nil {
			for _, granularity := range *request.TimestampGranularities {
				if err := mw.WriteField("timestamp_granularities", string(granularity)); err != nil {
					return nil, err
				}
			}
		}
		if err := writeFormFiles(mw, files); err != nil {
			return nil, err
		}
		if err := mw.Close(); err != nil {
			return nil, err
		}
		return c.do(ctx, http.MethodPost, c.baseURL+"/audio/transcriptions", providerQuery(provider), &buf, mw.FormDataContentType(), false)
	})
	if err := apiError(resp, err, "transcription"); err != nil {
		return nil, err
	}

	if !strings.HasPrefix(resp.Header().Get("Content-Type"), "application/json") {
		return &CreateTranscriptionResponseVerboseJSON{Text: string(resp.Body())}, nil
	}

	var result CreateTranscriptionResponseVerboseJSON
	if err := decode(resp, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// CreateSFX generates a sound effect or ambience clip from a text prompt, or
// scores a video when `Video` is set to an https URL or a base64 data URI
// (`/audio/sfx`, a gateway extension shaped like `/audio/speech`). Returns the
// raw audio bytes in the requested `response_format`. Unsupported providers
// return a 400 error.
func (c *clientImpl) CreateSFX(ctx context.Context, provider Provider, request CreateSFXRequest) ([]byte, error) {
	return c.rawBytes(ctx, http.MethodPost, "/audio/sfx", provider, request, "sfx")
}

// CreateMusic composes a music clip from a text prompt (`/audio/music`, a
// gateway extension shaped like `/audio/speech`). Returns the raw audio bytes
// in the requested `response_format`. Unsupported providers return a 400 error.
func (c *clientImpl) CreateMusic(ctx context.Context, provider Provider, request CreateMusicRequest) ([]byte, error) {
	return c.rawBytes(ctx, http.MethodPost, "/audio/music", provider, request, "music")
}

// CreateVideo starts an asynchronous video generation job using the
// OpenAI-compatible Videos API (`/videos`, multipart/form-data). Poll the
// returned job with RetrieveVideo until Status is completed, then fetch the
// bytes with DownloadVideoContent. Build file fields with
// openapi_types.File.InitFromBytes. Unsupported providers return a 400 error.
//
// Example:
//
//	job, err := client.CreateVideo(ctx, sdk.Elevenlabs, sdk.CreateVideoRequest{
//	    Model:  "elevenlabs/creatify-aurora",
//	    Prompt: new("A cat surfing"),
//	})
func (c *clientImpl) CreateVideo(ctx context.Context, provider Provider, request CreateVideoRequest) (*VideoJob, error) {
	files := map[string][]openapi_types.File{}
	if request.InputReference != nil {
		files["input_reference"] = []openapi_types.File{*request.InputReference}
	}
	if request.ReferenceImages != nil {
		files["reference_images"] = *request.ReferenceImages
	}
	if request.Audio != nil {
		files["audio"] = []openapi_types.File{*request.Audio}
	}
	if request.Video != nil {
		files["video"] = []openapi_types.File{*request.Video}
	}

	fields := map[string]string{"model": request.Model}
	if request.Prompt != nil {
		fields["prompt"] = *request.Prompt
	}
	if request.Seconds != nil {
		fields["seconds"] = *request.Seconds
	}
	if request.Size != nil {
		fields["size"] = *request.Size
	}
	if request.PreserveSpeech != nil {
		fields["preserve_speech"] = strconv.FormatBool(*request.PreserveSpeech)
	}
	if request.StartOffsetSeconds != nil {
		fields["start_offset_seconds"] = strconv.FormatFloat(float64(*request.StartOffsetSeconds), 'f', -1, 32)
	}

	resp, err := c.postMultipart(ctx, provider, "/videos", fields, files)
	return jsonResult[VideoJob](resp, err, "video")
}

// RetrieveVideo fetches the current state of a video generation job
// (`/videos/{video_id}`). The gateway keeps no job state, so pass the provider
// that created the job when the id alone is not enough to route the request.
func (c *clientImpl) RetrieveVideo(ctx context.Context, provider Provider, videoID string) (*VideoJob, error) {
	resp, err := c.executeWithRetry(ctx, func() (*response, error) {
		return c.do(ctx, http.MethodGet, c.baseURL+"/videos/"+url.PathEscape(videoID), providerQuery(provider), nil, "", false)
	})
	return jsonResult[VideoJob](resp, err, "video")
}

// DownloadVideoContent returns the rendered video bytes of a completed job
// (`/videos/{video_id}/content`). The gateway answers 404 while the job is
// still queued or in progress, or if it failed.
func (c *clientImpl) DownloadVideoContent(ctx context.Context, provider Provider, videoID string) ([]byte, error) {
	return c.rawBytes(ctx, http.MethodGet, "/videos/"+url.PathEscape(videoID)+"/content", provider, nil, "video")
}

// messagesAPIError builds an error from an Anthropic-format error body,
// falling back to the raw body when it doesn't parse.
func messagesAPIError(statusCode int, body []byte) error {
	var errorResp MessagesError
	if err := json.Unmarshal(body, &errorResp); err == nil && errorResp.Error.Message != "" {
		return fmt.Errorf("API error: %s (status code: %d)", errorResp.Error.Message, statusCode)
	}

	return rawBodyError("messages", statusCode, body)
}

// closeRawBody closes an unparsed (SetDoNotParseResponse) response body so the
// connection isn't leaked on error/retry paths. Safe on parsed responses,
// whose body has already been closed.
func closeRawBody(resp *response) {
	if resp == nil {
		return
	}
	if body := resp.RawBody(); body != nil {
		_ = body.Close()
	}
}

func boolPtr(b bool) *bool {
	return &b
}

// setJoinedQuery sets key to the comma-separated values, omitting the key when there are none
func setJoinedQuery[T ~string](query map[string]string, key string, values *[]T) {
	if values == nil || len(*values) == 0 {
		return
	}
	parts := make([]string, len(*values))
	for i, v := range *values {
		parts[i] = string(v)
	}
	query[key] = strings.Join(parts, ",")
}

// HealthCheck performs a health check request to verify API availability.
//
// Example:
//
//	client := sdk.NewClient(&sdk.ClientOptions{
//		BaseURL: "http://localhost:8080/v1",
//	})
//	ctx := context.Background()
//	err := client.HealthCheck(ctx)
//	if err != nil {
//	    log.Fatalf("Health check failed: %v", err)
//	}
func (c *clientImpl) HealthCheck(ctx context.Context) error {
	resp, err := c.executeWithRetry(ctx, func() (*response, error) {
		return c.do(ctx, http.MethodGet, fmt.Sprintf("%s/health", c.baseURL), nil, nil, "", false)
	})

	return apiError(resp, err, "health check")
}
