package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	assert "github.com/stretchr/testify/assert"
	require "github.com/stretchr/testify/require"

	openapi_types "github.com/oapi-codegen/runtime/types"
)

// Test helper functions - using the public NewMessageContent helper

func TestNewClient(t *testing.T) {
	client := NewClient(&ClientOptions{
		BaseURL: "http://localhost:8080/v1",
	})
	assert.NotNil(t, client, "NewClient should return a non-nil client")
}

func TestListModels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/models", r.URL.Path, "Path should be /v1/models")
		assert.Equal(t, http.MethodGet, r.Method, "Method should be GET")

		response := ListModelsResponse{
			Object: "list",
			Data: []Model{
				{
					ID:       "openai/gpt-4o",
					Object:   "model",
					Created:  1686935002,
					OwnedBy:  "openai",
					ServedBy: Openai,
				},
				{
					ID:       "groq/llama-3.3-70b-versatile",
					Object:   "model",
					Created:  1723651281,
					OwnedBy:  "groq",
					ServedBy: Groq,
				},
			},
		}

		w.Header().Set("Content-Type", "application/json")
		err := json.NewEncoder(w).Encode(response)
		assert.NoError(t, err)

	}))
	defer server.Close()

	baseURL := server.URL + "/v1"
	client := NewClient(&ClientOptions{
		BaseURL: baseURL,
	})

	ctx := context.Background()
	models, err := client.ListModels(ctx)

	assert.NoError(t, err)
	assert.NotNil(t, models)
	assert.Equal(t, "list", models.Object)
	assert.Len(t, models.Data, 2)
	assert.Equal(t, "openai/gpt-4o", models.Data[0].ID)
	assert.Equal(t, "groq/llama-3.3-70b-versatile", models.Data[1].ID)
}

type markingTransport struct {
	base   http.RoundTripper
	called bool
}

func (m *markingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	m.called = true
	req.Header.Set("X-Test-Injected", "1")
	return m.base.RoundTrip(req)
}

func TestNewClientTransportOption(t *testing.T) {
	var seen string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Get("X-Test-Injected")
		w.Header().Set("Content-Type", "application/json")
		err := json.NewEncoder(w).Encode(ListModelsResponse{Object: "list"})
		assert.NoError(t, err)
	}))
	defer server.Close()

	tr := &markingTransport{base: http.DefaultTransport}
	client := NewClient(&ClientOptions{
		BaseURL:   server.URL + "/v1",
		Transport: tr,
	})

	_, err := client.ListModels(context.Background())
	require.NoError(t, err)
	assert.True(t, tr.called, "custom transport should be invoked")
	assert.Equal(t, "1", seen, "header injected by the transport should reach the server")
}

func TestListProviderModels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/models", r.URL.Path, "Path should be /v1/models")
		assert.Equal(t, http.MethodGet, r.Method, "Method should be GET")
		assert.Equal(t, "openai", r.URL.Query().Get("provider"), "Provider should be specified in query")

		response := ListModelsResponse{
			Provider: providerPtr(Openai),
			Object:   "list",
			Data: []Model{
				{
					ID:       "openai/gpt-4o",
					Object:   "model",
					Created:  1686935002,
					OwnedBy:  "openai",
					ServedBy: Openai,
				},
				{
					ID:       "openai/gpt-4-turbo",
					Object:   "model",
					Created:  1687882410,
					OwnedBy:  "openai",
					ServedBy: Openai,
				},
			},
		}

		w.Header().Set("Content-Type", "application/json")
		err := json.NewEncoder(w).Encode(response)
		assert.NoError(t, err)
	}))
	defer server.Close()

	baseURL := server.URL + "/v1"
	client := NewClient(&ClientOptions{
		BaseURL: baseURL,
	})

	ctx := context.Background()
	models, err := client.ListProviderModels(ctx, Openai)

	assert.NoError(t, err)
	assert.NotNil(t, models)
	assert.Equal(t, Openai, *models.Provider)
	assert.Equal(t, "list", models.Object)
	assert.Len(t, models.Data, 2)
	assert.Equal(t, "openai/gpt-4o", models.Data[0].ID)
	assert.Equal(t, "openai/gpt-4-turbo", models.Data[1].ID)
}

func TestListModelsWithInclude(t *testing.T) {
	contextWindow := ContextWindow{Tokens: 128000, Source: ContextWindowSourceProvider}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/models", r.URL.Path, "Path should be /v1/models")
		assert.Equal(t, "context_window", r.URL.Query().Get("include"), "Include should be specified in query")

		response := ListModelsResponse{
			Object: "list",
			Data: []Model{
				{
					ID:            "openai/gpt-4o",
					Object:        "model",
					Created:       1686935002,
					OwnedBy:       "openai",
					ServedBy:      Openai,
					ContextWindow: &contextWindow,
				},
			},
		}

		w.Header().Set("Content-Type", "application/json")
		err := json.NewEncoder(w).Encode(response)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := NewClient(&ClientOptions{
		BaseURL: server.URL + "/v1",
	})

	models, err := client.ListModels(context.Background(), ListModelsParamsIncludeContextWindow)

	assert.NoError(t, err)
	assert.NotNil(t, models)
	assert.Len(t, models.Data, 1)
	require.NotNil(t, models.Data[0].ContextWindow)
	assert.Equal(t, contextWindow.Tokens, models.Data[0].ContextWindow.Tokens)
}

func TestListProviderModelsWithInclude(t *testing.T) {
	contextWindow := ContextWindow{Tokens: 200000, Source: ContextWindowSourceProvider}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/models", r.URL.Path, "Path should be /v1/models")
		assert.Equal(t, "openai", r.URL.Query().Get("provider"), "Provider should be specified in query")
		assert.Equal(t, "context_window,pricing", r.URL.Query().Get("include"), "Include should be comma-separated in query")

		response := ListModelsResponse{
			Provider: providerPtr(Openai),
			Object:   "list",
			Data: []Model{
				{
					ID:            "openai/gpt-4o",
					Object:        "model",
					Created:       1686935002,
					OwnedBy:       "openai",
					ServedBy:      Openai,
					ContextWindow: &contextWindow,
				},
			},
		}

		w.Header().Set("Content-Type", "application/json")
		err := json.NewEncoder(w).Encode(response)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := NewClient(&ClientOptions{
		BaseURL: server.URL + "/v1",
	})

	models, err := client.ListProviderModels(context.Background(), Openai, ListModelsParamsIncludeContextWindow, ListModelsParamsIncludePricing)

	assert.NoError(t, err)
	assert.NotNil(t, models)
	assert.Len(t, models.Data, 1)
	require.NotNil(t, models.Data[0].ContextWindow)
	assert.Equal(t, contextWindow.Tokens, models.Data[0].ContextWindow.Tokens)
}

func TestListProviderModelsEncodesProvider(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		assert.Equal(t, "/v1/models", r.URL.Path)
		assert.Equal(t, []string{"a&include=x"}, query["provider"], "Reserved characters should be encoded, not injected")
		assert.Len(t, query, 1, "No extra query parameters should be injected")

		w.Header().Set("Content-Type", "application/json")
		err := json.NewEncoder(w).Encode(ListModelsResponse{Object: "list", Data: []Model{}})
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := NewClient(&ClientOptions{
		BaseURL: server.URL + "/v1",
	})

	_, err := client.ListProviderModels(context.Background(), Provider("a&include=x"))
	assert.NoError(t, err)
}

func TestListModelsWithoutIncludeOmitsParam(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, present := r.URL.Query()["include"]
		assert.False(t, present, "include param should be absent when not requested")

		w.Header().Set("Content-Type", "application/json")
		err := json.NewEncoder(w).Encode(ListModelsResponse{Object: "list", Data: []Model{}})
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := NewClient(&ClientOptions{
		BaseURL: server.URL + "/v1",
	})

	_, err := client.ListModels(context.Background())
	assert.NoError(t, err)
}

func TestListModelsWithParamsQuery(t *testing.T) {
	local := Local
	audio := []Modality{ModalityAudio}
	audioImage := []Modality{ModalityAudio, ModalityImage}
	text := []Modality{ModalityText}
	video := []Modality{ModalityVideo}
	include := []ListModelsParamsInclude{ListModelsParamsIncludeModalities}

	tests := []struct {
		name   string
		params ListModelsParams
		query  string
	}{
		{name: "empty", params: ListModelsParams{}, query: ""},
		{name: "transcribe", params: ListModelsParams{InputModalities: &audio, OutputModalities: &text}, query: "input_modalities=audio&output_modalities=text"},
		{name: "local transcribe with include", params: ListModelsParams{Provider: &local, Include: &include, InputModalities: &audio, OutputModalities: &text}, query: "include=modalities&input_modalities=audio&output_modalities=text&provider=local"},
		{name: "multiple input modalities", params: ListModelsParams{InputModalities: &audioImage, OutputModalities: &video}, query: "input_modalities=audio%2Cimage&output_modalities=video"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, tt.query, r.URL.RawQuery)
				w.Header().Set("Content-Type", "application/json")
				err := json.NewEncoder(w).Encode(ListModelsResponse{Object: "list", Data: []Model{}})
				assert.NoError(t, err)
			}))
			defer server.Close()

			client := NewClient(&ClientOptions{BaseURL: server.URL + "/v1"})
			_, err := client.ListModelsWithParams(context.Background(), tt.params)
			assert.NoError(t, err)
		})
	}
}

func TestListProviderModels_APIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		err := json.NewEncoder(w).Encode(Error{
			Error: new("Invalid API key"),
		})
		assert.NoError(t, err)
	}))
	defer server.Close()

	baseURL := server.URL + "/v1"
	client := NewClient(&ClientOptions{
		BaseURL: baseURL,
	})

	ctx := context.Background()
	models, err := client.ListProviderModels(ctx, Groq)

	assert.Error(t, err)
	assert.Nil(t, models)
	assert.Contains(t, err.Error(), "API error")
}

func TestGenerateContent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/chat/completions", r.URL.Path, "Path should be /v1/chat/completions")
		assert.Equal(t, http.MethodPost, r.Method, "Method should be POST")
		assert.Equal(t, "openai", r.URL.Query().Get("provider"), "Provider should be specified in query")

		var requestBody CreateChatCompletionRequest
		err := json.NewDecoder(r.Body).Decode(&requestBody)
		assert.NoError(t, err, "Should be able to decode request body")
		assert.Equal(t, "gpt-4o", requestBody.Model, "Model should match")
		assert.Len(t, requestBody.Messages, 2, "Should have 2 messages")
		assert.Equal(t, System, requestBody.Messages[0].Role, "First message should have system role")
		assert.Equal(t, User, requestBody.Messages[1].Role, "Second message should have user role")

		response := CreateChatCompletionResponse{
			ID:      "chat-12345",
			Object:  "chat.completion",
			Created: 1693672537,
			Model:   "gpt-4o",
			Choices: []ChatCompletionChoice{
				{
					Index: 0,
					Message: Message{
						Role:    Assistant,
						Content: NewMessageContent("Go is a programming language designed by Google engineers in 2007. It's known for its simplicity, efficiency, and strong support for concurrency."),
					},
					FinishReason: Stop,
				},
			},
			Usage: &CompletionUsage{
				PromptTokens:     42,
				CompletionTokens: 25,
				TotalTokens:      67,
			},
		}

		w.Header().Set("Content-Type", "application/json")
		err = json.NewEncoder(w).Encode(response)
		assert.NoError(t, err, "Should be able to encode response")
	}))
	defer server.Close()

	baseURL := server.URL + "/v1"
	client := NewClient(&ClientOptions{
		BaseURL: baseURL,
	})

	ctx := context.Background()
	response, err := client.GenerateContent(
		ctx,
		Openai,
		"gpt-4o",
		[]Message{
			{
				Role:    System,
				Content: NewMessageContent("You are a helpful assistant."),
			},
			{
				Role:    User,
				Content: NewMessageContent("What is Go?"),
			},
		},
	)

	assert.NoError(t, err)
	assert.NotNil(t, response)
	assert.Equal(t, "chat-12345", response.ID)
	assert.Equal(t, "gpt-4o", response.Model)
	assert.Len(t, response.Choices, 1)
	assert.Equal(t, Assistant, response.Choices[0].Message.Role)

	// Extract text content from MessageContent
	responseText, err := response.Choices[0].Message.Content.AsMessageContent0()
	assert.NoError(t, err)
	assert.Contains(t, responseText, "Go is a programming language")

	assert.Equal(t, Stop, response.Choices[0].FinishReason)
	assert.NotNil(t, response.Usage)
	assert.Equal(t, int64(67), response.Usage.TotalTokens)
}

func TestGenerateContent_APIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		err := json.NewEncoder(w).Encode(Error{
			Error: new("Invalid model specified"),
		})
		assert.NoError(t, err)
	}))
	defer server.Close()

	baseURL := server.URL + "/v1"
	client := NewClient(&ClientOptions{
		BaseURL: baseURL,
	})

	ctx := context.Background()
	response, err := client.GenerateContent(
		ctx,
		Groq,
		"invalid-model",
		[]Message{
			{
				Role:    User,
				Content: NewMessageContent("What is Go?"),
			},
		},
	)

	assert.Error(t, err)
	assert.Nil(t, response)
	assert.Contains(t, err.Error(), "API error")
	assert.Contains(t, err.Error(), "Invalid model")
}

func TestGenerateContentStream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/chat/completions", r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "ollama", r.URL.Query().Get("provider"))

		var requestBody CreateChatCompletionRequest
		err := json.NewDecoder(r.Body).Decode(&requestBody)
		assert.NoError(t, err)
		assert.Equal(t, "llama2", requestBody.Model)
		assert.True(t, *requestBody.Stream)

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")

		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Fatalf("Streaming not supported")
		}

		chunk1 := `{"id": "chatcmpl-123","object": "chat.completion.chunk","created": 1698819810,"model": "llama2","choices": [{"delta": {"content": "Go"},"index": 0,"finish_reason": null}]}`
		chunk2 := `{"id": "chatcmpl-123","object": "chat.completion.chunk","created": 1698819810,"model": "llama2","choices": [{"delta": {"content": " is"},"index": 0,"finish_reason": null}]}`
		chunk3 := `{"id": "chatcmpl-123","object": "chat.completion.chunk","created": 1698819810,"model": "llama2","choices": [{"delta": {"content": " amazing"},"index": 0,"finish_reason": "stop"}]}`

		_, err = fmt.Fprintf(w, "data: %s\n\n", chunk1)
		require.NoError(t, err)
		flusher.Flush()

		_, err = fmt.Fprintf(w, "data: %s\n\n", chunk2)
		require.NoError(t, err)
		flusher.Flush()

		_, err = fmt.Fprintf(w, "data: %s\n\n", chunk3)
		require.NoError(t, err)
		flusher.Flush()

		_, err = fmt.Fprintf(w, "data: [DONE]\n\n")
		require.NoError(t, err)
		flusher.Flush()
	}))
	defer server.Close()

	baseURL := server.URL + "/v1"
	client := NewClient(&ClientOptions{
		BaseURL: baseURL,
	})
	ctx := context.Background()
	eventCh, err := client.GenerateContentStream(
		ctx,
		Ollama,
		"llama2",
		[]Message{
			{
				Role:    System,
				Content: NewMessageContent("You are a helpful assistant."),
			},
			{
				Role:    User,
				Content: NewMessageContent("What is Go?"),
			},
		},
	)

	assert.NoError(t, err)
	assert.NotNil(t, eventCh)

	var content string
	var eventCount int
	var streamEndReceived bool

	for event := range eventCh {
		eventCount++

		if event.Event != nil && *event.Event == StreamEnd {
			streamEndReceived = true
			continue
		}

		if event.Event != nil && *event.Event == ContentDelta && event.Data != nil {
			var streamResponse CreateChatCompletionStreamResponse
			err := json.Unmarshal(*event.Data, &streamResponse)
			if err != nil {
				continue
			}

			for _, choice := range streamResponse.Choices {
				if choice.Delta.Content != nil {
					content += *choice.Delta.Content
				}
			}
		}
	}

	assert.Equal(t, "Go is amazing", content)
	assert.Equal(t, 4, eventCount)
	assert.True(t, streamEndReceived)
}

// errClosingBody is a response body whose Close always fails, used to simulate
// a connection torn down mid-stream where rawBody.Close() returns an error.
type errClosingBody struct {
	io.Reader
}

func (errClosingBody) Close() error {
	return errors.New("simulated body close failure")
}

// closeErrRoundTripper serves a fixed SSE payload from a body that errors on Close.
type closeErrRoundTripper struct {
	payload string
}

func (rt closeErrRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	header := make(http.Header)
	header.Set("Content-Type", "text/event-stream")
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Proto:      "HTTP/1.1",
		ProtoMajor: 1,
		ProtoMinor: 1,
		Header:     header,
		Body:       errClosingBody{Reader: strings.NewReader(rt.payload)},
		Request:    req,
	}, nil
}

// TestGenerateContentStreamBodyCloseError is a regression test for issue #116:
// a failing rawBody.Close() must be handled gracefully and must never panic the
// host process. Before the fix this path called require.NoError(nil, err, ...),
// which panicked on a nil TestingT inside an unrecoverable goroutine and crashed
// the whole process. Reaching the assertions at all proves no panic occurred.
func TestGenerateContentStreamBodyCloseError(t *testing.T) {
	payload := `data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1698819810,"model":"llama2","choices":[{"delta":{"content":"hi"},"index":0,"finish_reason":"stop"}]}` + "\n\n" +
		"data: [DONE]\n\n"

	client := NewClient(&ClientOptions{
		BaseURL:   "http://stream.invalid/v1",
		Transport: closeErrRoundTripper{payload: payload},
	})

	ctx := context.Background()
	eventCh, err := client.GenerateContentStream(
		ctx,
		Ollama,
		"llama2",
		[]Message{
			{
				Role:    User,
				Content: NewMessageContent("hello"),
			},
		},
	)
	require.NoError(t, err)
	require.NotNil(t, eventCh)

	var content string
	var streamEndReceived bool
	for event := range eventCh {
		if event.Event == nil {
			continue
		}
		switch *event.Event {
		case ContentDelta:
			if event.Data == nil {
				continue
			}
			var streamResponse CreateChatCompletionStreamResponse
			if err := json.Unmarshal(*event.Data, &streamResponse); err != nil {
				continue
			}
			for _, choice := range streamResponse.Choices {
				if choice.Delta.Content != nil {
					content += *choice.Delta.Content
				}
			}
		case StreamEnd:
			streamEndReceived = true
		}
	}

	assert.Equal(t, "hi", content)
	assert.True(t, streamEndReceived)
}

func TestGenerateContentStream_APIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		err := json.NewEncoder(w).Encode(Error{
			Error: new("Invalid model for streaming"),
		})
		assert.NoError(t, err)
	}))
	defer server.Close()

	baseURL := server.URL + "/v1"
	client := NewClient(&ClientOptions{
		BaseURL: baseURL,
	})

	ctx := context.Background()
	eventCh, err := client.GenerateContentStream(
		ctx,
		Groq,
		"invalid-model",
		[]Message{
			{
				Role:    User,
				Content: NewMessageContent("What is Go?"),
			},
		},
	)

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "API error")

	_, open := <-eventCh
	assert.False(t, open, "Channel should be closed on error")
}

func TestCreateMessageStream_TruncatedErrorBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("partial"))
	}))
	defer server.Close()

	client := NewClient(&ClientOptions{BaseURL: server.URL + "/v1"})

	eventCh, err := client.CreateMessageStream(context.Background(), Anthropic, CreateMessagesRequest{Model: "claude"})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "status: 400")
	assert.Contains(t, err.Error(), "failed to read error response body")

	_, open := <-eventCh
	assert.False(t, open, "Channel should be closed on error")
}

func TestGenerateContentStream_ContextCancelTerminatesReader(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Errorf("Streaming not supported")
			return
		}

		for i := 0; i < 500; i++ {
			if _, err := fmt.Fprint(w, "data: 1\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}

		<-r.Context().Done()
	}))
	defer server.Close()

	client := NewClient(&ClientOptions{
		BaseURL: server.URL + "/v1",
	})

	ctx, cancel := context.WithCancel(context.Background())

	runtime.GC()
	time.Sleep(50 * time.Millisecond)
	baseline := runtime.NumGoroutine()

	eventCh, err := client.GenerateContentStream(
		ctx,
		Ollama,
		"llama2",
		[]Message{
			{Role: User, Content: NewMessageContent("What is Go?")},
		},
	)
	require.NoError(t, err)
	require.NotNil(t, eventCh)

	select {
	case <-eventCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected at least one stream event")
	}
	time.Sleep(200 * time.Millisecond)

	cancel()

	deadline := time.Now().Add(3 * time.Second)
	for runtime.NumGoroutine() > baseline {
		if time.Now().After(deadline) {
			t.Fatalf("reader goroutine did not terminate after context cancel (goroutines: %d, baseline: %d)", runtime.NumGoroutine(), baseline)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestHealthCheck(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/health", r.URL.Path, "Path should be /health")
		assert.Equal(t, http.MethodGet, r.Method, "Method should be GET")

		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	baseURL := server.URL
	client := NewClient(&ClientOptions{
		BaseURL: baseURL,
	})

	ctx := context.Background()
	err := client.HealthCheck(ctx)

	assert.NoError(t, err)
}

func TestHealthCheck_Error(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	baseURL := server.URL + "/v1"
	client := NewClient(&ClientOptions{
		BaseURL: baseURL,
		RetryConfig: &RetryConfig{
			Enabled: false,
		},
	})

	ctx := context.Background()
	err := client.HealthCheck(ctx)

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "health check request failed")
}

func TestWithOptions(t *testing.T) {
	testCases := []struct {
		name            string
		provider        Provider
		model           string
		messages        []Message
		options         *CreateChatCompletionRequest
		isStreaming     bool
		expectedOptions func(t *testing.T, req CreateChatCompletionRequest)
		mockResponse    func(t *testing.T) any
	}{
		{
			name:     "Basic content with no options",
			provider: Openai,
			model:    "openai/gpt-4o",
			messages: []Message{
				{Role: User, Content: NewMessageContent("Hello")},
			},
			options:     nil,
			isStreaming: false,
			expectedOptions: func(t *testing.T, req CreateChatCompletionRequest) {
				assert.Equal(t, "openai/gpt-4o", req.Model)
				assert.Equal(t, 1, len(req.Messages))
				assert.NotNil(t, req.Stream)
				assert.False(t, *req.Stream)
			},
			mockResponse: func(t *testing.T) any {
				return CreateChatCompletionResponse{
					ID:      "test-1",
					Object:  "chat.completion",
					Created: 1693672537,
					Model:   "openai/gpt-4o",
					Choices: []ChatCompletionChoice{
						{
							Index: 0,
							Message: Message{
								Role:    Assistant,
								Content: NewMessageContent("Hello there!"),
							},
							FinishReason: Stop,
						},
					},
				}
			},
		},
		{
			name:     "Content with reasoning format parsed",
			provider: Anthropic,
			model:    "anthropic/claude-3-opus-20240229",
			messages: []Message{
				{Role: User, Content: NewMessageContent("What is the square root of 144?")},
			},
			options: &CreateChatCompletionRequest{
				ReasoningFormat: new("parsed"),
			},
			isStreaming: false,
			expectedOptions: func(t *testing.T, req CreateChatCompletionRequest) {
				assert.Equal(t, "anthropic/claude-3-opus-20240229", req.Model)
				assert.NotNil(t, req.ReasoningFormat)
				assert.Equal(t, "parsed", *req.ReasoningFormat)
				assert.NotNil(t, req.Stream)
				assert.False(t, *req.Stream)
			},
			mockResponse: func(t *testing.T) any {
				reasoningContent := "I need to calculate the square root of 144. The square root of a number is a value that, when multiplied by itself, gives the original number. For 144, the square root is 12 because 12 × 12 = 144."
				return CreateChatCompletionResponse{
					ID:      "test-2",
					Object:  "chat.completion",
					Created: 1693672537,
					Model:   "anthropic/claude-3-opus-20240229",
					Choices: []ChatCompletionChoice{
						{
							Index: 0,
							Message: Message{
								Role:             Assistant,
								Content:          NewMessageContent("The square root of 144 is 12."),
								ReasoningContent: &reasoningContent,
								Reasoning:        &reasoningContent,
							},
							FinishReason: Stop,
						},
					},
				}
			},
		},
		{
			name:     "Content with reasoning format raw",
			provider: Anthropic,
			model:    "anthropic/claude-3-opus-20240229",
			messages: []Message{
				{Role: User, Content: NewMessageContent("What is the square root of 144?")},
			},
			options: &CreateChatCompletionRequest{
				ReasoningFormat: new("raw"),
			},
			isStreaming: false,
			expectedOptions: func(t *testing.T, req CreateChatCompletionRequest) {
				assert.Equal(t, "anthropic/claude-3-opus-20240229", req.Model)
				assert.NotNil(t, req.ReasoningFormat)
				assert.Equal(t, "raw", *req.ReasoningFormat)
				assert.NotNil(t, req.Stream)
				assert.False(t, *req.Stream)
			},
			mockResponse: func(t *testing.T) any {
				return CreateChatCompletionResponse{
					ID:      "test-3",
					Object:  "chat.completion",
					Created: 1693672537,
					Model:   "anthropic/claude-3-opus-20240229",
					Choices: []ChatCompletionChoice{
						{
							Index: 0,
							Message: Message{
								Role:    Assistant,
								Content: NewMessageContent("<think>\nI need to calculate the square root of 144. \n\nThe square root of a number is a value that, when multiplied by itself, gives the original number.\n\nFor 144:\n√144 = x means x² = 144\n\n12² = 144 because 12 × 12 = 144\n\nTherefore, √144 = 12\n</think>\n\nThe square root of 144 is 12."),
							},
							FinishReason: Stop,
						},
					},
				}
			},
		},
		{
			name:     "Streaming content with options",
			provider: Ollama,
			model:    "ollama/llama2",
			messages: []Message{
				{Role: User, Content: NewMessageContent("Tell me about streaming")},
			},
			options: &CreateChatCompletionRequest{
				Stream: boolPtr(false),
			},
			isStreaming: true,
			expectedOptions: func(t *testing.T, req CreateChatCompletionRequest) {
				assert.Equal(t, "ollama/llama2", req.Model)
				assert.NotNil(t, req.Stream)
				assert.True(t, *req.Stream)
			},
			mockResponse: func(t *testing.T) any {
				return nil
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/v1/chat/completions", r.URL.Path)
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, string(tc.provider), r.URL.Query().Get("provider"))

				var requestBody CreateChatCompletionRequest
				err := json.NewDecoder(r.Body).Decode(&requestBody)
				assert.NoError(t, err)

				tc.expectedOptions(t, requestBody)

				if tc.isStreaming {
					w.Header().Set("Content-Type", "text/event-stream")
					w.Header().Set("Cache-Control", "no-cache")
					w.Header().Set("Connection", "keep-alive")

					flusher, ok := w.(http.Flusher)
					if !ok {
						t.Fatalf("Streaming not supported")
					}

					chunk := `{"id": "chatcmpl-123","object": "chat.completion.chunk","created": 1698819810,"model": "ollama/llama2","choices": [{"delta": {"content": "Streaming content"},"index": 0,"finish_reason": null}]}`
					_, err = fmt.Fprintf(w, "data: %s\n\n", chunk)
					require.NoError(t, err)
					flusher.Flush()

					_, err = fmt.Fprintf(w, "data: [DONE]\n\n")
					require.NoError(t, err)
					flusher.Flush()
				} else {
					resp := tc.mockResponse(t)
					w.Header().Set("Content-Type", "application/json")
					err = json.NewEncoder(w).Encode(resp)
					assert.NoError(t, err)
				}
			}))
			defer server.Close()

			baseURL := server.URL + "/v1"
			client := NewClient(&ClientOptions{
				BaseURL: baseURL,
			})

			if tc.options != nil {
				client = client.WithOptions(tc.options)
			}

			ctx := context.Background()

			if tc.isStreaming {
				events, err := client.GenerateContentStream(ctx, tc.provider, tc.model, tc.messages)
				assert.NoError(t, err)
				assert.NotNil(t, events)

				var content string
				var eventCount int

				for event := range events {
					eventCount++

					if event.Event != nil && *event.Event == ContentDelta {
						var streamResponse CreateChatCompletionStreamResponse
						err := json.Unmarshal(*event.Data, &streamResponse)
						if err != nil {
							continue
						}

						for _, choice := range streamResponse.Choices {
							if choice.Delta.Content != nil {
								content += *choice.Delta.Content
							}
						}
					}
				}

				assert.Equal(t, "Streaming content", content)
				assert.Equal(t, 2, eventCount)
			} else {
				result, err := client.GenerateContent(ctx, tc.provider, tc.model, tc.messages)
				assert.NoError(t, err)
				assert.NotNil(t, result)

				if tc.name == "Content with reasoning format" {
					assert.NotNil(t, result.Choices[0].Message.ReasoningContent)
					assert.NotNil(t, result.Choices[0].Message.Reasoning)
					assert.Contains(t, *result.Choices[0].Message.Reasoning, "square root of 144")
				}
			}
		})
	}
}

func TestWithHeaders(t *testing.T) {
	tests := []struct {
		name            string
		initialHeaders  map[string]string
		withHeaders     map[string]string
		singleHeaders   map[string]string
		expectedHeaders map[string]string
	}{
		{
			name: "Set headers from ClientOptions",
			initialHeaders: map[string]string{
				"X-Initial-Header": "initial-value",
				"User-Agent":       "test-app/1.0",
			},
			expectedHeaders: map[string]string{
				"X-Initial-Header": "initial-value",
				"User-Agent":       "test-app/1.0",
			},
		},
		{
			name: "WithHeaders sets multiple headers",
			withHeaders: map[string]string{
				"X-Custom-Header-1": "value1",
				"X-Custom-Header-2": "value2",
			},
			expectedHeaders: map[string]string{
				"X-Custom-Header-1": "value1",
				"X-Custom-Header-2": "value2",
			},
		},
		{
			name: "WithHeader sets single header",
			singleHeaders: map[string]string{
				"X-Single-Header": "single-value",
			},
			expectedHeaders: map[string]string{
				"X-Single-Header": "single-value",
			},
		},
		{
			name: "Mixed headers from options and methods",
			initialHeaders: map[string]string{
				"X-Initial": "initial",
			},
			withHeaders: map[string]string{
				"X-Multi-1": "multi1",
				"X-Multi-2": "multi2",
			},
			singleHeaders: map[string]string{
				"X-Single": "single",
			},
			expectedHeaders: map[string]string{
				"X-Initial": "initial",
				"X-Multi-1": "multi1",
				"X-Multi-2": "multi2",
				"X-Single":  "single",
			},
		},
		{
			name: "Headers override",
			initialHeaders: map[string]string{
				"X-Override": "initial",
			},
			withHeaders: map[string]string{
				"X-Override": "withHeaders",
			},
			singleHeaders: map[string]string{
				"X-Override": "withHeader",
			},
			expectedHeaders: map[string]string{
				"X-Override": "withHeader",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				for key, expectedValue := range tt.expectedHeaders {
					actualValue := r.Header.Get(key)
					assert.Equal(t, expectedValue, actualValue, "Header %s should have value %s", key, expectedValue)
				}

				response := ListModelsResponse{Object: "list", Data: []Model{}}
				w.Header().Set("Content-Type", "application/json")
				err := json.NewEncoder(w).Encode(response)
				assert.NoError(t, err)
			}))
			defer server.Close()

			baseURL := server.URL + "/v1"
			client := NewClient(&ClientOptions{
				BaseURL: baseURL,
				Headers: tt.initialHeaders,
			})

			if tt.withHeaders != nil {
				client = client.WithHeaders(tt.withHeaders)
			}

			for key, value := range tt.singleHeaders {
				client = client.WithHeader(key, value)
			}

			ctx := context.Background()
			_, err := client.ListModels(ctx)
			assert.NoError(t, err)
		})
	}
}

func TestHeadersInAllRequests(t *testing.T) {
	customHeaders := map[string]string{
		"X-API-Version": "v1.0",
		"X-Client-ID":   "test-client",
	}

	testCases := []struct {
		name     string
		endpoint string
		makeCall func(client Client) error
	}{
		{
			name:     "ListModels",
			endpoint: "/v1/models",
			makeCall: func(client Client) error {
				_, err := client.ListModels(context.Background())
				return err
			},
		},
		{
			name:     "ListProviderModels",
			endpoint: "/v1/models",
			makeCall: func(client Client) error {
				_, err := client.ListProviderModels(context.Background(), Openai)
				return err
			},
		},
		{
			name:     "HealthCheck",
			endpoint: "/v1/health",
			makeCall: func(client Client) error {
				return client.HealthCheck(context.Background())
			},
		},
		{
			name:     "GenerateContent",
			endpoint: "/v1/chat/completions",
			makeCall: func(client Client) error {
				_, err := client.GenerateContent(context.Background(), Openai, "gpt-4o", []Message{{Role: User, Content: NewMessageContent("test")}})
				return err
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				for key, expectedValue := range customHeaders {
					actualValue := r.Header.Get(key)
					assert.Equal(t, expectedValue, actualValue, "Header %s should be present in %s request", key, tc.name)
				}

				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/v1/models":
					response := ListModelsResponse{Object: "list", Data: []Model{}}
					err := json.NewEncoder(w).Encode(response)
					assert.NoError(t, err)
				case "/v1/health":
					w.WriteHeader(http.StatusOK)
				case "/v1/chat/completions":
					response := CreateChatCompletionResponse{
						ID:      "test",
						Object:  "chat.completion",
						Created: 123456789,
						Model:   "gpt-4o",
						Choices: []ChatCompletionChoice{{
							Index:        0,
							FinishReason: Stop,
							Message:      Message{Role: Assistant, Content: NewMessageContent("test response")},
						}},
					}
					err := json.NewEncoder(w).Encode(response)
					assert.NoError(t, err)
				}
			}))
			defer server.Close()

			baseURL := server.URL + "/v1"
			client := NewClient(&ClientOptions{
				BaseURL: baseURL,
				Headers: customHeaders,
			})

			err := tc.makeCall(client)
			assert.NoError(t, err)
		})
	}
}

func TestWithMiddlewareOptions(t *testing.T) {
	tests := []struct {
		name            string
		middlewareOpts  *MiddlewareOptions
		expectedHeaders map[string]string
	}{
		{
			name:           "nil middleware options",
			middlewareOpts: nil,
			expectedHeaders: map[string]string{
				"X-MCP-Bypass":      "",
				"X-Direct-Provider": "",
			},
		},
		{
			name: "skip MCP only",
			middlewareOpts: &MiddlewareOptions{
				SkipMCP: true,
			},
			expectedHeaders: map[string]string{
				"X-MCP-Bypass":      "true",
				"X-Direct-Provider": "",
			},
		},
		{
			name: "direct provider only",
			middlewareOpts: &MiddlewareOptions{
				DirectProvider: true,
			},
			expectedHeaders: map[string]string{
				"X-MCP-Bypass":      "",
				"X-Direct-Provider": "true",
			},
		},
		{
			name: "all middleware options enabled",
			middlewareOpts: &MiddlewareOptions{
				SkipMCP:        true,
				DirectProvider: true,
			},
			expectedHeaders: map[string]string{
				"X-MCP-Bypass":      "true",
				"X-Direct-Provider": "true",
			},
		},
		{
			name: "mixed middleware options",
			middlewareOpts: &MiddlewareOptions{
				SkipMCP:        true,
				DirectProvider: true,
			},
			expectedHeaders: map[string]string{
				"X-MCP-Bypass":      "true",
				"X-Direct-Provider": "true",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				for header, expectedValue := range tt.expectedHeaders {
					actualValue := r.Header.Get(header)
					if expectedValue == "" {
						assert.Empty(t, actualValue, "Header %s should be empty or not present", header)
					} else {
						assert.Equal(t, expectedValue, actualValue, "Header %s should have value %s", header, expectedValue)
					}
				}

				response := ListModelsResponse{Object: "list", Data: []Model{}}
				w.Header().Set("Content-Type", "application/json")
				err := json.NewEncoder(w).Encode(response)
				assert.NoError(t, err)
			}))
			defer server.Close()

			baseURL := server.URL + "/v1"
			client := NewClient(&ClientOptions{
				BaseURL: baseURL,
			})

			client = client.WithMiddlewareOptions(tt.middlewareOpts)

			ctx := context.Background()
			_, err := client.ListModels(ctx)
			assert.NoError(t, err)
		})
	}
}

func TestMiddlewareOptionsInAllRequests(t *testing.T) {
	middlewareOpts := &MiddlewareOptions{
		SkipMCP:        true,
		DirectProvider: true,
	}

	expectedHeaders := map[string]string{
		"X-MCP-Bypass":      "true",
		"X-Direct-Provider": "true",
	}

	testCases := []struct {
		name     string
		endpoint string
		makeCall func(client Client) error
	}{
		{
			name:     "ListModels",
			endpoint: "/v1/models",
			makeCall: func(client Client) error {
				_, err := client.ListModels(context.Background())
				return err
			},
		},
		{
			name:     "ListProviderModels",
			endpoint: "/v1/models",
			makeCall: func(client Client) error {
				_, err := client.ListProviderModels(context.Background(), Openai)
				return err
			},
		},
		{
			name:     "GenerateContent",
			endpoint: "/v1/chat/completions",
			makeCall: func(client Client) error {
				_, err := client.GenerateContent(context.Background(), Openai, "gpt-4o", []Message{
					{Role: User, Content: NewMessageContent("test")},
				})
				return err
			},
		},
		{
			name:     "HealthCheck",
			endpoint: "/v1/health",
			makeCall: func(client Client) error {
				return client.HealthCheck(context.Background())
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				for header, expectedValue := range expectedHeaders {
					actualValue := r.Header.Get(header)
					assert.Equal(t, expectedValue, actualValue, "Header %s should have value %s", header, expectedValue)
				}

				switch r.URL.Path {
				case "/v1/models":
					response := ListModelsResponse{Object: "list", Data: []Model{}}
					w.Header().Set("Content-Type", "application/json")
					err := json.NewEncoder(w).Encode(response)
					assert.NoError(t, err)
				case "/v1/chat/completions":
					response := CreateChatCompletionResponse{
						ID:      "test-id",
						Object:  "chat.completion",
						Created: 1234567890,
						Model:   "gpt-4o",
						Choices: []ChatCompletionChoice{
							{
								Index: 0,
								Message: Message{
									Role:    Assistant,
									Content: NewMessageContent("Test response"),
								},
								FinishReason: "stop",
							},
						},
					}
					w.Header().Set("Content-Type", "application/json")
					err := json.NewEncoder(w).Encode(response)
					assert.NoError(t, err)
				case "/v1/health":
					w.WriteHeader(http.StatusOK)
				}
			}))
			defer server.Close()

			baseURL := server.URL + "/v1"
			client := NewClient(&ClientOptions{
				BaseURL: baseURL,
			})

			client = client.WithMiddlewareOptions(middlewareOpts)

			err := tc.makeCall(client)
			assert.NoError(t, err)
		})
	}
}

func TestMiddlewareOptionsChaining(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "true", r.Header.Get("X-MCP-Bypass"))
		assert.Equal(t, "", r.Header.Get("X-Direct-Provider"))

		assert.Equal(t, "custom-value", r.Header.Get("X-Custom-Header"))

		response := ListModelsResponse{Object: "list", Data: []Model{}}
		w.Header().Set("Content-Type", "application/json")
		err := json.NewEncoder(w).Encode(response)
		assert.NoError(t, err)
	}))
	defer server.Close()

	baseURL := server.URL + "/v1"
	client := NewClient(&ClientOptions{
		BaseURL: baseURL,
	})

	client = client.
		WithHeader("X-Custom-Header", "custom-value").
		WithMiddlewareOptions(&MiddlewareOptions{
			SkipMCP:        true,
			DirectProvider: true,
		}).
		WithMiddlewareOptions(&MiddlewareOptions{
			SkipMCP: true,
		})

	ctx := context.Background()
	_, err := client.ListModels(ctx)
	assert.NoError(t, err)
}

func providerPtr(p Provider) *Provider {
	return &p
}

func TestRetryLogic(t *testing.T) {
	tests := []struct {
		name          string
		retryConfig   *RetryConfig
		statusCodes   []int
		networkErrors []bool
		expectedCalls int
		expectedError bool
	}{
		{
			name: "no retry on success",
			retryConfig: &RetryConfig{
				Enabled:           true,
				MaxAttempts:       3,
				InitialBackoffSec: 1,
				MaxBackoffSec:     10,
				BackoffMultiplier: 2,
			},
			statusCodes:   []int{200},
			networkErrors: []bool{false},
			expectedCalls: 1,
			expectedError: false,
		},
		{
			name: "retry on 500 error",
			retryConfig: &RetryConfig{
				Enabled:           true,
				MaxAttempts:       3,
				InitialBackoffSec: 1,
				MaxBackoffSec:     10,
				BackoffMultiplier: 2,
			},
			statusCodes:   []int{500, 500, 200},
			networkErrors: []bool{false, false, false},
			expectedCalls: 3,
			expectedError: false,
		},
		{
			name: "retry on 503 error",
			retryConfig: &RetryConfig{
				Enabled:           true,
				MaxAttempts:       3,
				InitialBackoffSec: 1,
				MaxBackoffSec:     10,
				BackoffMultiplier: 2,
			},
			statusCodes:   []int{503, 503, 200},
			networkErrors: []bool{false, false, false},
			expectedCalls: 3,
			expectedError: false,
		},
		{
			name: "retry on 429 error",
			retryConfig: &RetryConfig{
				Enabled:           true,
				MaxAttempts:       3,
				InitialBackoffSec: 1,
				MaxBackoffSec:     10,
				BackoffMultiplier: 2,
			},
			statusCodes:   []int{429, 429, 200},
			networkErrors: []bool{false, false, false},
			expectedCalls: 3,
			expectedError: false,
		},
		{
			name: "max attempts exhausted",
			retryConfig: &RetryConfig{
				Enabled:           true,
				MaxAttempts:       3,
				InitialBackoffSec: 1,
				MaxBackoffSec:     10,
				BackoffMultiplier: 2,
			},
			statusCodes:   []int{500, 500, 500},
			networkErrors: []bool{false, false, false},
			expectedCalls: 3,
			expectedError: true,
		},
		{
			name: "no retry on 400 error",
			retryConfig: &RetryConfig{
				Enabled:           true,
				MaxAttempts:       3,
				InitialBackoffSec: 1,
				MaxBackoffSec:     10,
				BackoffMultiplier: 2,
			},
			statusCodes:   []int{400},
			networkErrors: []bool{false},
			expectedCalls: 1,
			expectedError: true,
		},
		{
			name: "retry disabled",
			retryConfig: &RetryConfig{
				Enabled: false,
			},
			statusCodes:   []int{500},
			networkErrors: []bool{false},
			expectedCalls: 1,
			expectedError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			callCount := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if callCount < len(tt.statusCodes) {
					w.WriteHeader(tt.statusCodes[callCount])
					if tt.statusCodes[callCount] == 200 {
						response := ListModelsResponse{Object: "list", Data: []Model{}}
						err := json.NewEncoder(w).Encode(response)
						assert.NoError(t, err)
					} else {
						err := json.NewEncoder(w).Encode(Error{Error: new("Server error")})
						assert.NoError(t, err)
					}
				}
				callCount++
			}))
			defer server.Close()

			baseURL := server.URL + "/v1"
			client := NewClient(&ClientOptions{
				BaseURL:     baseURL,
				RetryConfig: tt.retryConfig,
			})

			ctx := context.Background()
			_, err := client.ListModels(ctx)

			assert.Equal(t, tt.expectedCalls, callCount)
			if tt.expectedError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestRetryConfigDefaults(t *testing.T) {
	client := NewClient(&ClientOptions{
		BaseURL: "http://localhost:8080/v1",
	})

	clientImpl, ok := client.(*clientImpl)
	require.True(t, ok)
	require.NotNil(t, clientImpl.retryConfig)

	assert.True(t, clientImpl.retryConfig.Enabled)
	assert.Equal(t, 3, clientImpl.retryConfig.MaxAttempts)
	assert.Equal(t, 2, clientImpl.retryConfig.InitialBackoffSec)
	assert.Equal(t, 30, clientImpl.retryConfig.MaxBackoffSec)
	assert.Equal(t, 2, clientImpl.retryConfig.BackoffMultiplier)
}

func TestCustomRetryConfig(t *testing.T) {
	customConfig := &RetryConfig{
		Enabled:           false,
		MaxAttempts:       5,
		InitialBackoffSec: 1,
		MaxBackoffSec:     60,
		BackoffMultiplier: 3,
	}

	client := NewClient(&ClientOptions{
		BaseURL:     "http://localhost:8080/v1",
		RetryConfig: customConfig,
	})

	clientImpl, ok := client.(*clientImpl)
	require.True(t, ok)
	require.NotNil(t, clientImpl.retryConfig)

	assert.False(t, clientImpl.retryConfig.Enabled)
	assert.Equal(t, 5, clientImpl.retryConfig.MaxAttempts)
	assert.Equal(t, 1, clientImpl.retryConfig.InitialBackoffSec)
	assert.Equal(t, 60, clientImpl.retryConfig.MaxBackoffSec)
	assert.Equal(t, 3, clientImpl.retryConfig.BackoffMultiplier)
}

func TestCalculateBackoff(t *testing.T) {
	config := &RetryConfig{
		InitialBackoffSec: 2,
		MaxBackoffSec:     30,
		BackoffMultiplier: 2,
	}

	tests := []struct {
		attempt  int
		expected time.Duration
	}{
		{0, 0},
		{1, 2 * time.Second},
		{2, 4 * time.Second},
		{3, 8 * time.Second},
		{4, 16 * time.Second},
		{5, 30 * time.Second},
		{6, 30 * time.Second},
	}

	for _, tt := range tests {
		t.Run(fmt.Sprintf("attempt_%d", tt.attempt), func(t *testing.T) {
			result := calculateBackoff(tt.attempt, config)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestParseRetryAfter(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected time.Duration
		ok       bool
	}{
		{
			name:     "empty string",
			input:    "",
			expected: 0,
			ok:       false,
		},
		{
			name:     "seconds as integer",
			input:    "120",
			expected: 120 * time.Second,
			ok:       true,
		},
		{
			name:     "seconds as decimal",
			input:    "1.5",
			expected: 1500 * time.Millisecond,
			ok:       true,
		},
		{
			name:     "zero seconds",
			input:    "0",
			expected: 0,
			ok:       true,
		},
		{
			name:     "invalid format",
			input:    "invalid",
			expected: 0,
			ok:       false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			duration, ok := parseRetryAfter(tt.input)
			assert.Equal(t, tt.ok, ok, "parseRetryAfter(%q) ok = %v, want %v", tt.input, ok, tt.ok)
			if ok {
				assert.Equal(t, tt.expected, duration, "parseRetryAfter(%q) = %v, want %v", tt.input, duration, tt.expected)
			}
		})
	}

	t.Run("http-date future", func(t *testing.T) {
		futureTime := time.Now().Add(30 * time.Second)
		httpDate := futureTime.UTC().Format(http.TimeFormat)
		duration, ok := parseRetryAfter(httpDate)
		assert.True(t, ok, "parseRetryAfter with future HTTP-date should return true")
		assert.InDelta(t, 30*time.Second, duration, float64(1*time.Second), "Duration should be approximately 30 seconds")
	})

	t.Run("http-date past", func(t *testing.T) {
		pastTime := time.Now().Add(-30 * time.Second)
		httpDate := pastTime.UTC().Format(http.TimeFormat)
		duration, ok := parseRetryAfter(httpDate)
		assert.False(t, ok, "parseRetryAfter with past HTTP-date should return false")
		assert.Equal(t, time.Duration(0), duration, "Duration for past date should be 0")
	})
}

func TestIsRetryableStatusCode(t *testing.T) {
	defaultConfig := getDefaultRetryConfig()

	tests := []struct {
		statusCode int
		expected   bool
	}{
		{200, false},
		{400, false},
		{401, false},
		{403, false},
		{404, false},
		{408, true},
		{429, true},
		{500, true},
		{502, true},
		{503, true},
		{504, true},
	}

	for _, tt := range tests {
		t.Run(fmt.Sprintf("status_%d", tt.statusCode), func(t *testing.T) {
			result := isRetryableStatusCode(tt.statusCode, defaultConfig)
			assert.Equal(t, tt.expected, result)
		})
	}
}

// opaqueError hides the wrapped error's text so tests exercise errors.Is, not the string fallback.
type opaqueError struct{ err error }

func (e opaqueError) Error() string { return "opaque" }
func (e opaqueError) Unwrap() error { return e.err }

func TestIsRetryableErrorWrappedErrno(t *testing.T) {
	tests := []struct {
		name     string
		errno    syscall.Errno
		expected bool
	}{
		{"connection_refused", syscall.ECONNREFUSED, true},
		{"connection_reset", syscall.ECONNRESET, true},
		{"permission_denied", syscall.EPERM, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opErr := &net.OpError{Op: "write", Net: "tcp", Err: os.NewSyscallError("write", tt.errno)}
			assert.Equal(t, tt.expected, isRetryableError(opaqueError{err: opErr}))
		})
	}
}

func TestRetryWithContext(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		w.WriteHeader(http.StatusInternalServerError)
		err := json.NewEncoder(w).Encode(Error{Error: new("Server error")})
		assert.NoError(t, err)
	}))
	defer server.Close()

	baseURL := server.URL + "/v1"
	client := NewClient(&ClientOptions{
		BaseURL: baseURL,
		RetryConfig: &RetryConfig{
			Enabled:           true,
			MaxAttempts:       5,
			InitialBackoffSec: 2,
			MaxBackoffSec:     10,
			BackoffMultiplier: 2,
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()

	_, err := client.ListModels(ctx)

	assert.Error(t, err)
	assert.GreaterOrEqual(t, callCount, 1)
	assert.LessOrEqual(t, callCount, 5)
}

// TestRetryContextCancelledPreservesError verifies that when the context is
// cancelled while executeWithRetry is sleeping between attempts, the returned
// error preserves both the cancellation cause and the underlying HTTP failure
// that triggered the retry (regression test for issue #118).
func TestRetryContextCancelledPreservesError(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		w.WriteHeader(http.StatusInternalServerError)
		err := json.NewEncoder(w).Encode(Error{Error: new("Server error")})
		assert.NoError(t, err)
	}))
	defer server.Close()

	baseURL := server.URL + "/v1"
	client := NewClient(&ClientOptions{
		BaseURL: baseURL,
		RetryConfig: &RetryConfig{
			Enabled:           true,
			MaxAttempts:       5,
			InitialBackoffSec: 1,
			MaxBackoffSec:     10,
			BackoffMultiplier: 2,
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	_, err := client.ListModels(ctx)

	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Contains(t, err.Error(), "HTTP 500")
	assert.GreaterOrEqual(t, callCount, 1)
}

func TestCustomRetryableStatusCodes(t *testing.T) {
	tests := []struct {
		name              string
		customStatusCodes []int
		statusCode        int
		expected          bool
	}{
		{
			name:              "custom codes include 418",
			customStatusCodes: []int{418, 422},
			statusCode:        418,
			expected:          true,
		},
		{
			name:              "custom codes exclude 500",
			customStatusCodes: []int{418, 422},
			statusCode:        500,
			expected:          false,
		},
		{
			name:              "custom codes include 422",
			customStatusCodes: []int{418, 422},
			statusCode:        422,
			expected:          true,
		},
		{
			name:              "custom codes exclude 200",
			customStatusCodes: []int{418, 422},
			statusCode:        200,
			expected:          false,
		},
		{
			name:              "empty custom codes use defaults",
			customStatusCodes: []int{},
			statusCode:        500,
			expected:          true,
		},
		{
			name:              "nil custom codes use defaults",
			customStatusCodes: nil,
			statusCode:        500,
			expected:          true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := &RetryConfig{
				RetryableStatusCodes: tt.customStatusCodes,
			}
			result := isRetryableStatusCode(tt.statusCode, config)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestRetryCallback(t *testing.T) {
	var callbackCalls []struct {
		attempt int
		err     error
		delay   time.Duration
	}

	retryConfig := &RetryConfig{
		Enabled:           true,
		MaxAttempts:       3,
		InitialBackoffSec: 1,
		MaxBackoffSec:     10,
		BackoffMultiplier: 2,
		OnRetry: func(attempt int, err error, delay time.Duration) {
			callbackCalls = append(callbackCalls, struct {
				attempt int
				err     error
				delay   time.Duration
			}{attempt, err, delay})
		},
	}

	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if callCount < 2 {
			w.WriteHeader(http.StatusInternalServerError)
			err := json.NewEncoder(w).Encode(Error{Error: new("Server error")})
			assert.NoError(t, err)
		} else {
			w.WriteHeader(http.StatusOK)
			response := ListModelsResponse{Object: "list", Data: []Model{}}
			err := json.NewEncoder(w).Encode(response)
			assert.NoError(t, err)
		}
		callCount++
	}))
	defer server.Close()

	baseURL := server.URL + "/v1"
	client := NewClient(&ClientOptions{
		BaseURL:     baseURL,
		RetryConfig: retryConfig,
	})

	ctx := context.Background()
	_, err := client.ListModels(ctx)

	assert.NoError(t, err)
	assert.Equal(t, 3, callCount)
	assert.Len(t, callbackCalls, 2)

	assert.Equal(t, 1, callbackCalls[0].attempt)
	assert.Contains(t, callbackCalls[0].err.Error(), "HTTP 500")
	assert.Equal(t, 1*time.Second, callbackCalls[0].delay)

	assert.Equal(t, 2, callbackCalls[1].attempt)
	assert.Contains(t, callbackCalls[1].err.Error(), "HTTP 500")
	assert.Equal(t, 2*time.Second, callbackCalls[1].delay)
}

func TestRetryWithCustomStatusCodesAndCallback(t *testing.T) {
	var callbackCalls []struct {
		attempt int
		err     error
		delay   time.Duration
	}

	retryConfig := &RetryConfig{
		Enabled:              true,
		MaxAttempts:          3,
		InitialBackoffSec:    1,
		MaxBackoffSec:        10,
		BackoffMultiplier:    2,
		RetryableStatusCodes: []int{418, 503},
		OnRetry: func(attempt int, err error, delay time.Duration) {
			callbackCalls = append(callbackCalls, struct {
				attempt int
				err     error
				delay   time.Duration
			}{attempt, err, delay})
		},
	}

	tests := []struct {
		name           string
		statusCodes    []int
		expectRetries  bool
		expectedCalls  int
		callbackCounts int
	}{
		{
			name:           "retry on custom 418 status code",
			statusCodes:    []int{418, 418, 200},
			expectRetries:  true,
			expectedCalls:  3,
			callbackCounts: 2,
		},
		{
			name:           "retry on custom 503 status code",
			statusCodes:    []int{503, 200},
			expectRetries:  true,
			expectedCalls:  2,
			callbackCounts: 1,
		},
		{
			name:           "no retry on non-custom 500 status code",
			statusCodes:    []int{500},
			expectRetries:  false,
			expectedCalls:  1,
			callbackCounts: 0,
		},
		{
			name:           "no retry on 400 status code",
			statusCodes:    []int{400},
			expectRetries:  false,
			expectedCalls:  1,
			callbackCounts: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			callbackCalls = nil
			callCount := 0

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if callCount < len(tt.statusCodes) {
					w.WriteHeader(tt.statusCodes[callCount])
					if tt.statusCodes[callCount] == 200 {
						response := ListModelsResponse{Object: "list", Data: []Model{}}
						err := json.NewEncoder(w).Encode(response)
						assert.NoError(t, err)
					} else {
						err := json.NewEncoder(w).Encode(Error{Error: new("Server error")})
						assert.NoError(t, err)
					}
				}
				callCount++
			}))
			defer server.Close()

			baseURL := server.URL + "/v1"
			client := NewClient(&ClientOptions{
				BaseURL:     baseURL,
				RetryConfig: retryConfig,
			})

			ctx := context.Background()
			_, err := client.ListModels(ctx)

			assert.Equal(t, tt.expectedCalls, callCount)
			assert.Len(t, callbackCalls, tt.callbackCounts)

			if tt.expectRetries && tt.statusCodes[len(tt.statusCodes)-1] == 200 {
				assert.NoError(t, err)
			} else if !tt.expectRetries || tt.statusCodes[len(tt.statusCodes)-1] != 200 {
				assert.Error(t, err)
			}
		})
	}
}

func TestRetryAfterHeader(t *testing.T) {
	tests := []struct {
		name             string
		retryAfterValues []string
		expectedDelays   []time.Duration
		tolerance        time.Duration
	}{
		{
			name:             "retry with seconds in header",
			retryAfterValues: []string{"2", "1", ""},
			expectedDelays:   []time.Duration{2 * time.Second, 1 * time.Second},
			tolerance:        100 * time.Millisecond,
		},
		{
			name:             "retry with decimal seconds",
			retryAfterValues: []string{"0.5", ""},
			expectedDelays:   []time.Duration{500 * time.Millisecond},
			tolerance:        100 * time.Millisecond,
		},
		{
			name:             "no retry-after header falls back to exponential backoff",
			retryAfterValues: []string{"", "", ""},
			expectedDelays:   []time.Duration{2 * time.Second, 4 * time.Second},
			tolerance:        100 * time.Millisecond,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			callCount := 0
			retryDelays := []time.Duration{}
			lastRequestTime := time.Now()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if callCount > 0 {
					retryDelays = append(retryDelays, time.Since(lastRequestTime))
				}
				lastRequestTime = time.Now()

				if callCount < len(tt.retryAfterValues)-1 {
					if tt.retryAfterValues[callCount] != "" {
						w.Header().Set("Retry-After", tt.retryAfterValues[callCount])
					}
					w.WriteHeader(http.StatusTooManyRequests)
					err := json.NewEncoder(w).Encode(Error{Error: new("Rate limited")})
					assert.NoError(t, err)
				} else {
					w.WriteHeader(http.StatusOK)
					response := ListModelsResponse{Object: "list", Data: []Model{}}
					err := json.NewEncoder(w).Encode(response)
					assert.NoError(t, err)
				}
				callCount++
			}))
			defer server.Close()

			baseURL := server.URL + "/v1"
			client := NewClient(&ClientOptions{
				BaseURL: baseURL,
				RetryConfig: &RetryConfig{
					Enabled:           true,
					MaxAttempts:       len(tt.retryAfterValues),
					InitialBackoffSec: 2,
					MaxBackoffSec:     30,
					BackoffMultiplier: 2,
				},
			})

			ctx := context.Background()
			_, err := client.ListModels(ctx)

			assert.NoError(t, err)
			assert.Equal(t, len(tt.retryAfterValues), callCount)
			assert.Len(t, retryDelays, len(tt.expectedDelays))

			for i, expectedDelay := range tt.expectedDelays {
				assert.InDelta(t, expectedDelay, retryDelays[i], float64(tt.tolerance),
					"Retry delay %d should be approximately %v, got %v", i+1, expectedDelay, retryDelays[i])
			}
		})
	}
}

func TestRetryAfterHeaderWithHTTPDate(t *testing.T) {
	callCount := 0
	var actualDelay time.Duration
	lastRequestTime := time.Now()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if callCount > 0 {
			actualDelay = time.Since(lastRequestTime)
		}
		lastRequestTime = time.Now()

		if callCount == 0 {
			futureTime := time.Now().Add(3 * time.Second)
			w.Header().Set("Retry-After", futureTime.UTC().Format(http.TimeFormat))
			w.WriteHeader(http.StatusTooManyRequests)
			err := json.NewEncoder(w).Encode(Error{Error: new("Rate limited")})
			assert.NoError(t, err)
		} else {
			w.WriteHeader(http.StatusOK)
			response := ListModelsResponse{Object: "list", Data: []Model{}}
			err := json.NewEncoder(w).Encode(response)
			assert.NoError(t, err)
		}
		callCount++
	}))
	defer server.Close()

	baseURL := server.URL + "/v1"
	client := NewClient(&ClientOptions{
		BaseURL: baseURL,
		RetryConfig: &RetryConfig{
			Enabled:           true,
			MaxAttempts:       3,
			InitialBackoffSec: 1,
			MaxBackoffSec:     10,
			BackoffMultiplier: 2,
		},
	})

	ctx := context.Background()
	_, err := client.ListModels(ctx)

	assert.NoError(t, err)
	assert.Equal(t, 2, callCount)
	assert.InDelta(t, 3*time.Second, actualDelay, float64(1*time.Second),
		"Retry delay should be approximately 3 seconds based on HTTP-date header")
}

func TestRateLimitErrorWhenRetryAfterExceedsMaxBackoff(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		w.Header().Set("Retry-After", "7200")
		w.WriteHeader(http.StatusTooManyRequests)
		assert.NoError(t, json.NewEncoder(w).Encode(Error{Error: new("you have reached your session usage limit")}))
	}))
	defer server.Close()

	client := NewClient(&ClientOptions{
		BaseURL: server.URL + "/v1",
		RetryConfig: &RetryConfig{
			Enabled:           true,
			MaxAttempts:       3,
			InitialBackoffSec: 1,
			MaxBackoffSec:     30,
			BackoffMultiplier: 2,
		},
	})

	_, err := client.GenerateContentStream(context.Background(), Openai, "gpt-4", nil)

	var rateLimit *RateLimitError
	require.ErrorAs(t, err, &rateLimit)
	assert.Equal(t, 1, callCount, "a quota wall must not be retried")
	assert.Equal(t, http.StatusTooManyRequests, rateLimit.StatusCode)
	assert.Equal(t, 2*time.Hour, rateLimit.RetryAfter)
	assert.Equal(t, "you have reached your session usage limit", rateLimit.Message)
}

func TestRetryConfigWithNilCallback(t *testing.T) {
	retryConfig := &RetryConfig{
		Enabled:           true,
		MaxAttempts:       2,
		InitialBackoffSec: 1,
		MaxBackoffSec:     10,
		BackoffMultiplier: 2,
		OnRetry:           nil,
	}

	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if callCount == 0 {
			w.WriteHeader(http.StatusInternalServerError)
			err := json.NewEncoder(w).Encode(Error{Error: new("Server error")})
			assert.NoError(t, err)
		} else {
			w.WriteHeader(http.StatusOK)
			response := ListModelsResponse{Object: "list", Data: []Model{}}
			err := json.NewEncoder(w).Encode(response)
			assert.NoError(t, err)
		}
		callCount++
	}))
	defer server.Close()

	baseURL := server.URL + "/v1"
	client := NewClient(&ClientOptions{
		BaseURL:     baseURL,
		RetryConfig: retryConfig,
	})

	ctx := context.Background()
	_, err := client.ListModels(ctx)

	assert.NoError(t, err)
	assert.Equal(t, 2, callCount)
}

func TestOllamaCloudProvider(t *testing.T) {
	t.Run("ListProviderModels for Ollama Cloud", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "/v1/models", r.URL.Path, "Path should be /v1/models")
			assert.Equal(t, http.MethodGet, r.Method, "Method should be GET")
			assert.Equal(t, "ollama_cloud", r.URL.Query().Get("provider"), "Provider should be ollama_cloud")

			response := ListModelsResponse{
				Provider: providerPtr(OllamaCloud),
				Object:   "list",
				Data: []Model{
					{
						ID:       "ollama_cloud/gpt-oss:20b",
						Object:   "model",
						Created:  1730419200,
						OwnedBy:  "ollama_cloud",
						ServedBy: OllamaCloud,
					},
					{
						ID:       "ollama_cloud/llama3.3:70b",
						Object:   "model",
						Created:  1730419200,
						OwnedBy:  "ollama_cloud",
						ServedBy: OllamaCloud,
					},
				},
			}

			w.Header().Set("Content-Type", "application/json")
			err := json.NewEncoder(w).Encode(response)
			assert.NoError(t, err)
		}))
		defer server.Close()

		baseURL := server.URL + "/v1"
		client := NewClient(&ClientOptions{
			BaseURL: baseURL,
		})

		ctx := context.Background()
		models, err := client.ListProviderModels(ctx, OllamaCloud)

		assert.NoError(t, err)
		assert.NotNil(t, models)
		assert.Equal(t, OllamaCloud, *models.Provider)
		assert.Len(t, models.Data, 2)
		assert.Equal(t, "ollama_cloud/gpt-oss:20b", models.Data[0].ID)
		assert.Equal(t, "ollama_cloud/llama3.3:70b", models.Data[1].ID)
	})

	t.Run("GenerateContent with Ollama Cloud", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "/v1/chat/completions", r.URL.Path, "Path should be /v1/chat/completions")
			assert.Equal(t, http.MethodPost, r.Method, "Method should be POST")
			assert.Equal(t, "ollama_cloud", r.URL.Query().Get("provider"), "Provider should be ollama_cloud")

			var req CreateChatCompletionRequest
			err := json.NewDecoder(r.Body).Decode(&req)
			assert.NoError(t, err)
			assert.Equal(t, "ollama_cloud/gpt-oss:20b", req.Model)

			response := CreateChatCompletionResponse{
				ID:      "chatcmpl-test-ollama-cloud",
				Object:  "chat.completion",
				Created: 1730419200,
				Model:   "ollama_cloud/gpt-oss:20b",
				Choices: []ChatCompletionChoice{
					{
						Index: 0,
						Message: Message{
							Role:    Assistant,
							Content: NewMessageContent("Hello! I'm an AI assistant powered by Ollama Cloud. How can I help you today?"),
						},
						FinishReason: Stop,
					},
				},
				Usage: &CompletionUsage{
					PromptTokens:     10,
					CompletionTokens: 20,
					TotalTokens:      30,
				},
			}

			w.Header().Set("Content-Type", "application/json")
			err = json.NewEncoder(w).Encode(response)
			assert.NoError(t, err)
		}))
		defer server.Close()

		baseURL := server.URL + "/v1"
		client := NewClient(&ClientOptions{
			BaseURL: baseURL,
		})

		ctx := context.Background()
		messages := []Message{
			{Role: User, Content: NewMessageContent("Hello")},
		}

		response, err := client.GenerateContent(ctx, OllamaCloud, "ollama_cloud/gpt-oss:20b", messages)

		assert.NoError(t, err)
		assert.NotNil(t, response)
		assert.Equal(t, "chatcmpl-test-ollama-cloud", response.ID)
		assert.Equal(t, "ollama_cloud/gpt-oss:20b", response.Model)
		assert.Len(t, response.Choices, 1)

		responseText, err := response.Choices[0].Message.Content.AsMessageContent0()
		assert.NoError(t, err)
		assert.Equal(t, "Hello! I'm an AI assistant powered by Ollama Cloud. How can I help you today?", responseText)
	})
}

func TestCompletionUsageUnmarshalsTokenDetails(t *testing.T) {
	chunk := []byte(`{
		"id": "chatcmpl-1",
		"object": "chat.completion.chunk",
		"created": 1,
		"model": "deepseek/deepseek-chat",
		"choices": [],
		"usage": {
			"prompt_tokens": 2006,
			"completion_tokens": 300,
			"total_tokens": 2306,
			"prompt_tokens_details": {"cached_tokens": 1920, "audio_tokens": 0},
			"completion_tokens_details": {"reasoning_tokens": 42}
		}
	}`)

	var streamResponse CreateChatCompletionStreamResponse
	require.NoError(t, json.Unmarshal(chunk, &streamResponse))
	require.NotNil(t, streamResponse.Usage)
	require.NotNil(t, streamResponse.Usage.PromptTokensDetails)
	require.NotNil(t, streamResponse.Usage.PromptTokensDetails.CachedTokens)
	assert.Equal(t, int64(1920), *streamResponse.Usage.PromptTokensDetails.CachedTokens)
	require.NotNil(t, streamResponse.Usage.CompletionTokensDetails)
	require.NotNil(t, streamResponse.Usage.CompletionTokensDetails.ReasoningTokens)
	assert.Equal(t, int64(42), *streamResponse.Usage.CompletionTokensDetails.ReasoningTokens)

	var legacy CompletionUsage
	require.NoError(t, json.Unmarshal([]byte(`{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3}`), &legacy))
	assert.Nil(t, legacy.PromptTokensDetails, "payloads without details must stay valid")
}

func TestCreateMessage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/messages", r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "anthropic", r.URL.Query().Get("provider"))

		var requestBody CreateMessagesRequest
		err := json.NewDecoder(r.Body).Decode(&requestBody)
		assert.NoError(t, err)
		assert.Equal(t, "claude-sonnet-5", requestBody.Model)
		assert.Equal(t, 1024, requestBody.MaxTokens)
		assert.False(t, *requestBody.Stream)
		assert.Len(t, requestBody.Messages, 1)

		w.Header().Set("Content-Type", "application/json")
		_, err = fmt.Fprint(w, `{
			"id": "msg_123",
			"type": "message",
			"role": "assistant",
			"model": "claude-sonnet-5",
			"content": [{"type": "text", "text": "Go is a programming language."}],
			"stop_reason": "end_turn",
			"usage": {"input_tokens": 10, "output_tokens": 7}
		}`)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := NewClient(&ClientOptions{BaseURL: server.URL + "/v1"})

	var content MessagesMessage_Content
	require.NoError(t, content.FromMessagesMessageContent0("What is Go?"))

	response, err := client.CreateMessage(context.Background(), Anthropic, CreateMessagesRequest{
		Model:     "claude-sonnet-5",
		MaxTokens: 1024,
		Messages:  []MessagesMessage{{Role: MessagesMessageRoleUser, Content: content}},
	})

	assert.NoError(t, err)
	assert.NotNil(t, response)
	assert.Equal(t, "msg_123", response.ID)
	require.Len(t, response.Content, 1)
	textBlock, err := response.Content[0].AsMessagesTextBlock()
	assert.NoError(t, err)
	assert.Equal(t, "Go is a programming language.", textBlock.Text)
}

func TestCreateMessage_APIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, err := fmt.Fprint(w, `{"type": "error", "error": {"type": "not_supported_error", "message": "The Messages API is not supported by this provider yet."}}`)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := NewClient(&ClientOptions{BaseURL: server.URL + "/v1"})

	var content MessagesMessage_Content
	require.NoError(t, content.FromMessagesMessageContent0("What is Go?"))

	response, err := client.CreateMessage(context.Background(), Groq, CreateMessagesRequest{
		Model:     "some-model",
		MaxTokens: 1024,
		Messages:  []MessagesMessage{{Role: MessagesMessageRoleUser, Content: content}},
	})

	assert.Error(t, err)
	assert.Nil(t, response)
	assert.Contains(t, err.Error(), "not supported")
}

func TestCreateMessageStream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/messages", r.URL.Path)

		var requestBody CreateMessagesRequest
		err := json.NewDecoder(r.Body).Decode(&requestBody)
		assert.NoError(t, err)
		assert.True(t, *requestBody.Stream)

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, ok := w.(http.Flusher)
		require.True(t, ok, "Streaming not supported")

		chunks := []string{
			`{"type": "message_start", "message": {"id": "msg_123", "type": "message", "role": "assistant", "model": "claude-sonnet-5", "content": [], "stop_reason": null, "usage": {"input_tokens": 10, "output_tokens": 0}}}`,
			`{"type": "content_block_delta", "index": 0, "delta": {"type": "text_delta", "text": "Go is"}}`,
			`{"type": "content_block_delta", "index": 0, "delta": {"type": "text_delta", "text": " amazing"}}`,
			`{"type": "message_stop"}`,
		}
		for _, chunk := range chunks {
			_, err := fmt.Fprintf(w, "data: %s\n\n", chunk)
			require.NoError(t, err)
			flusher.Flush()
		}
		_, err = fmt.Fprint(w, "data: [DONE]\n\n")
		require.NoError(t, err)
		flusher.Flush()
	}))
	defer server.Close()

	client := NewClient(&ClientOptions{BaseURL: server.URL + "/v1"})

	var content MessagesMessage_Content
	require.NoError(t, content.FromMessagesMessageContent0("What is Go?"))

	events, err := client.CreateMessageStream(context.Background(), Anthropic, CreateMessagesRequest{
		Model:     "claude-sonnet-5",
		MaxTokens: 1024,
		Messages:  []MessagesMessage{{Role: MessagesMessageRoleUser, Content: content}},
	})
	require.NoError(t, err)

	var text string
	var sawStreamEnd bool
	for event := range events {
		require.NotNil(t, event.Event)
		switch *event.Event {
		case ContentDelta:
			var streamEvent MessagesStreamEvent
			require.NoError(t, json.Unmarshal(*event.Data, &streamEvent))
			if streamEvent.Delta != nil && streamEvent.Delta.Text != nil {
				text += *streamEvent.Delta.Text
			}
		case StreamEnd:
			sawStreamEnd = true
		}
	}

	assert.Equal(t, "Go is amazing", text)
	assert.True(t, sawStreamEnd)
}

func TestCreateImage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/images/generations", r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "openai", r.URL.Query().Get("provider"))

		var requestBody CreateImageRequest
		err := json.NewDecoder(r.Body).Decode(&requestBody)
		assert.NoError(t, err)
		assert.Equal(t, "A cute cat", requestBody.Prompt)

		response := ImagesResponse{
			Created: 1730419200,
			Data: []Image{
				{
					URL:           new("https://example.com/image.png"),
					RevisedPrompt: new("A cute cat in a garden"),
				},
			},
			Usage: &struct {
				InputTokens        *int64 `json:"input_tokens,omitempty"`
				InputTokensDetails *struct {
					CachedTokens *int64 `json:"cached_tokens,omitempty"`
				} `json:"input_tokens_details,omitempty"`
				OutputTokens *int64 `json:"output_tokens,omitempty"`
				TotalTokens  *int64 `json:"total_tokens,omitempty"`
			}{
				InputTokens:  new(int64(42)),
				OutputTokens: new(int64(25)),
				TotalTokens:  new(int64(67)),
			},
		}

		w.Header().Set("Content-Type", "application/json")
		err = json.NewEncoder(w).Encode(response)
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := NewClient(&ClientOptions{BaseURL: server.URL + "/v1"})

	response, err := client.CreateImage(context.Background(), Openai, CreateImageRequest{
		Prompt: "A cute cat",
	})

	assert.NoError(t, err)
	assert.NotNil(t, response)
	assert.Equal(t, int64(1730419200), response.Created)
	require.Len(t, response.Data, 1)
	assert.Equal(t, "https://example.com/image.png", *response.Data[0].URL)
	assert.Equal(t, "A cute cat in a garden", *response.Data[0].RevisedPrompt)
	require.NotNil(t, response.Usage)
	assert.Equal(t, int64(42), *response.Usage.InputTokens)
	assert.Equal(t, int64(25), *response.Usage.OutputTokens)
	assert.Equal(t, int64(67), *response.Usage.TotalTokens)
}

const (
	decisionsPath             = "/v1/decisions"
	decisionsModel            = "openai/gpt-6-luna"
	decisionsInput            = "Buy now!!!"
	decisionsQuestionName     = "is_spam"
	decisionsNotSupportedBody = `{"error":"The Decisions API is not supported by this provider yet."}`
	decisionsNotSupportedMsg  = "The Decisions API is not supported by this provider yet."
)

func spamDecisionRequest(t *testing.T) CreateDecisionRequest {
	t.Helper()
	var input CreateDecisionRequest_Input
	require.NoError(t, input.FromCreateDecisionRequestInput0(decisionsInput))
	return CreateDecisionRequest{
		Model: decisionsModel,
		Input: input,
		Questions: []DecisionQuestion{{
			Name:         decisionsQuestionName,
			Type:         Predicate,
			Instructions: "Is this message spam?",
		}},
	}
}

func TestCreateDecision(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, decisionsPath, r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "openai", r.URL.Query().Get("provider"))

		var requestBody CreateDecisionRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&requestBody))
		assert.Equal(t, decisionsModel, requestBody.Model)
		require.Len(t, requestBody.Questions, 1)
		assert.Equal(t, decisionsQuestionName, requestBody.Questions[0].Name)

		w.Header().Set("Content-Type", "application/json")
		_, err := w.Write([]byte(`{"answers":[{"name":"is_spam","type":"predicate","answer":true}],"usage":{"input_tokens":12}}`))
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := NewClient(&ClientOptions{BaseURL: server.URL + "/v1"})
	decision, err := client.CreateDecision(context.Background(), Openai, spamDecisionRequest(t))

	require.NoError(t, err)
	require.NotNil(t, decision)
	require.NotNil(t, decision.Answers)
	require.Len(t, *decision.Answers, 1)
	assert.Equal(t, decisionsQuestionName, (*decision.Answers)[0]["name"])
	assert.Equal(t, true, (*decision.Answers)[0]["answer"])
	require.NotNil(t, decision.Usage)
	assert.Equal(t, 12, *decision.Usage.InputTokens)
}

func TestCreateDecision_ProviderNotSupported(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, decisionsPath, r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
		_, err := w.Write([]byte(decisionsNotSupportedBody))
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := NewClient(&ClientOptions{BaseURL: server.URL + "/v1"})
	decision, err := client.CreateDecision(context.Background(), Openai, spamDecisionRequest(t))

	require.Error(t, err)
	assert.Nil(t, decision)
	assert.Contains(t, err.Error(), decisionsNotSupportedMsg)
}

func TestCreateImage_APIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		err := json.NewEncoder(w).Encode(Error{
			Error: new("The Images API is not supported by this provider yet."),
		})
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := NewClient(&ClientOptions{BaseURL: server.URL + "/v1"})

	response, err := client.CreateImage(context.Background(), Groq, CreateImageRequest{
		Prompt: "A cute cat",
	})

	assert.Error(t, err)
	assert.Nil(t, response)
	assert.Contains(t, err.Error(), "API error")
	assert.Contains(t, err.Error(), "not supported")
}

func TestCreateImageEdit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/images/edits", r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "openai", r.URL.Query().Get("provider"))
		assert.Contains(t, r.Header.Get("Content-Type"), "multipart/form-data")

		err := r.ParseMultipartForm(1 << 20)
		assert.NoError(t, err)
		assert.Equal(t, "Add a hat", r.FormValue("prompt"))
		assert.Equal(t, "2", r.FormValue("n"))
		assert.Equal(t, "high", r.FormValue("quality"))

		file, header, err := r.FormFile("image")
		require.NoError(t, err)
		defer func() { _ = file.Close() }()
		assert.Equal(t, "cat.png", header.Filename)
		data, err := io.ReadAll(file)
		assert.NoError(t, err)
		assert.Equal(t, []byte("png-bytes"), data)

		mask, _, err := r.FormFile("mask")
		require.NoError(t, err)
		defer func() { _ = mask.Close() }()

		w.Header().Set("Content-Type", "application/json")
		err = json.NewEncoder(w).Encode(ImagesResponse{
			Created: 1730419200,
			Data:    []Image{{URL: new("https://example.com/edited.png")}},
		})
		assert.NoError(t, err)
	}))
	defer server.Close()

	client := NewClient(&ClientOptions{BaseURL: server.URL + "/v1"})

	var image, maskFile openapi_types.File
	image.InitFromBytes([]byte("png-bytes"), "cat.png")
	maskFile.InitFromBytes([]byte("mask-bytes"), "mask.png")
	quality := CreateImageEditMultipartBodyQualityHigh

	response, err := client.CreateImageEdit(context.Background(), Openai, CreateImageEditMultipartBody{
		Image:   image,
		Mask:    &maskFile,
		Prompt:  "Add a hat",
		N:       new(2),
		Quality: &quality,
	})

	assert.NoError(t, err)
	require.NotNil(t, response)
	require.Len(t, response.Data, 1)
	assert.Equal(t, "https://example.com/edited.png", *response.Data[0].URL)
}

func TestNonPositiveMaxAttemptsSendsSingleRequest(t *testing.T) {
	for _, maxAttempts := range []int{0, -1} {
		t.Run(fmt.Sprintf("MaxAttempts=%d", maxAttempts), func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"object":"list","data":[]}`))
			}))
			defer server.Close()

			client := NewClient(&ClientOptions{
				BaseURL: server.URL + "/v1",
				RetryConfig: &RetryConfig{
					Enabled:     true,
					MaxAttempts: maxAttempts,
				},
			})

			response, err := client.ListModels(context.Background())

			assert.NoError(t, err)
			require.NotNil(t, response)
			assert.Equal(t, 1, requests)
		})
	}
}

func TestReadSSEStreamReadErrorIsValidJSON(t *testing.T) {
	message := `upstream said "no" \ closing`
	body := io.NopCloser(iotest.ErrReader(errors.New(message)))
	eventChan := make(chan SSEvent, 1)

	readSSEStream(context.Background(), body, eventChan)

	event, ok := <-eventChan
	require.True(t, ok, "expected an error event before the channel closes")
	require.NotNil(t, event.Data)

	var payload Error
	require.NoError(t, json.Unmarshal(*event.Data, &payload))
	require.NotNil(t, payload.Error)
	assert.Equal(t, message, *payload.Error)
}
