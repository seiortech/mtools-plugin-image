package imgproc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestFetchAIModelAndRuntimeSuccessAndChecksumMismatch(t *testing.T) {
	modelPayload := []byte("mock-onnx-u2netp-weights")
	modelSum := sha256.Sum256(modelPayload)
	modelHex := hex.EncodeToString(modelSum[:])

	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/u2netp.onnx" {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(modelPayload)),
					Header:     make(http.Header),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Body:       io.NopCloser(bytes.NewReader(nil)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	dataDir := t.TempDir()
	cfg := ModelFetcherConfig{
		ModelURL:       "https://example.invalid/u2netp.onnx",
		ExpectedSHA256: modelHex,
		SkipORT:        true,
		HTTPClient:     client,
	}

	modelPath, err := FetchAIModelAndRuntime(context.Background(), dataDir, cfg, nil)
	if err != nil {
		t.Fatalf("FetchAIModelAndRuntime: %v", err)
	}
	if _, err := os.Stat(modelPath); err != nil {
		t.Fatalf("expected model at %s: %v", modelPath, err)
	}

	// Verify checksum mismatch is rejected cleanly and temp file is not committed
	badDir := t.TempDir()
	cfg.ExpectedSHA256 = "0000000000000000000000000000000000000000000000000000000000000000"
	_, err = FetchAIModelAndRuntime(context.Background(), badDir, cfg, nil)
	if !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(badDir, "models", "u2netp.onnx")); !os.IsNotExist(statErr) {
		t.Fatalf("expected bad model file not to be committed")
	}
}
