package sdk

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	assert "github.com/stretchr/testify/assert"
	require "github.com/stretchr/testify/require"

	openapi_types "github.com/oapi-codegen/runtime/types"
)

func TestCreateTranscription(t *testing.T) {
	tests := []struct {
		name        string
		contentType string
		status      int
		body        string
		wantText    string
		wantErr     string
	}{
		{
			name:        "verbose json",
			contentType: "application/json",
			status:      http.StatusOK,
			body:        `{"text":"hello world","language":"en","duration":1.5,"segments":[{"id":0,"start":0,"end":1.5,"text":"hello world"}]}`,
			wantText:    "hello world",
		},
		{
			name:        "plain text",
			contentType: "text/plain; charset=utf-8",
			status:      http.StatusOK,
			body:        "hello world\n",
			wantText:    "hello world\n",
		},
		{
			name:        "provider not supported",
			contentType: "application/json",
			status:      http.StatusBadRequest,
			body:        `{"error": "Transcription is not supported by this provider yet."}`,
			wantErr:     "Transcription is not supported by this provider yet.",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/v1/audio/transcriptions", r.URL.Path)
				assert.Equal(t, http.MethodPost, r.Method)
				require.NoError(t, r.ParseMultipartForm(1<<20))
				assert.Equal(t, "local/whisper-tiny", r.FormValue("model"))
				assert.Equal(t, "en", r.FormValue("language"))
				assert.Equal(t, "verbose_json", r.FormValue("response_format"))
				assert.Equal(t, []string{"segment", "word"}, r.MultipartForm.Value["timestamp_granularities"])

				file, header, err := r.FormFile("file")
				require.NoError(t, err)
				defer func() { _ = file.Close() }()
				assert.Equal(t, "speech.wav", header.Filename)
				data := make([]byte, 8)
				n, _ := file.Read(data)
				assert.Equal(t, "RIFFwav", string(data[:n]))

				w.Header().Set("Content-Type", tt.contentType)
				w.WriteHeader(tt.status)
				_, err = w.Write([]byte(tt.body))
				assert.NoError(t, err)
			}))
			defer server.Close()

			client := NewClient(&ClientOptions{
				BaseURL:     server.URL + "/v1",
				RetryConfig: &RetryConfig{Enabled: false},
			})

			var file openapi_types.File
			file.InitFromBytes([]byte("RIFFwav"), "speech.wav")
			language := "en"
			format := CreateTranscriptionRequestResponseFormatVerboseJSON
			granularities := []CreateTranscriptionRequestTimestampGranularities{TranscriptionTimestampSegment, TranscriptionTimestampWord}
			result, err := client.CreateTranscription(context.Background(), "", CreateTranscriptionRequest{
				File:                   file,
				Model:                  "local/whisper-tiny",
				Language:               &language,
				ResponseFormat:         &format,
				TimestampGranularities: &granularities,
			})

			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Nil(t, result)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantText, result.Text)
		})
	}
}
