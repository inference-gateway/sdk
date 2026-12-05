// Usage:
//
//	INFERENCE_GATEWAY_URL=http://localhost:8080/v1 go run main.go speech.wav
//
// Requires a gateway running with AUDIO_ENABLED=true. The local
// whisper engine needs no provider key.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	sdk "github.com/inference-gateway/sdk"
)

func main() {
	if len(os.Args) < 2 {
		log.Fatal("usage: go run main.go <audio.wav>")
	}
	audio, err := os.ReadFile(os.Args[1])
	if err != nil {
		log.Fatalf("Error reading audio: %v", err)
	}

	client := sdk.NewClient(&sdk.ClientOptions{
		BaseURL: os.Getenv("INFERENCE_GATEWAY_URL"),
	})

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	var file openapi_types.File
	file.InitFromBytes(audio, os.Args[1])
	result, err := client.CreateTranscription(ctx, "", sdk.CreateTranscriptionRequest{
		File:  file,
		Model: "local/whisper-tiny",
	})
	if err != nil {
		log.Fatalf("Error: %v", err)
	}

	fmt.Println(result.Text)
}
