package imgproc

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func buildTestZIP(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func serveBytesWithRange(archive []byte, supportRange bool) roundTripFunc {
	return func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodHead {
			h := make(http.Header)
			h.Set("Content-Length", strconv.Itoa(len(archive)))
			if supportRange {
				h.Set("Accept-Ranges", "bytes")
			}
			return &http.Response{
				StatusCode:    http.StatusOK,
				ContentLength: int64(len(archive)),
				Header:        h,
				Body:          io.NopCloser(bytes.NewReader(nil)),
			}, nil
		}
		rng := r.Header.Get("Range")
		if supportRange && strings.HasPrefix(rng, "bytes=") {
			spec := strings.TrimPrefix(rng, "bytes=")
			parts := strings.SplitN(spec, "-", 2)
			start, _ := strconv.ParseInt(parts[0], 10, 64)
			end := int64(len(archive)) - 1
			if len(parts) == 2 && parts[1] != "" {
				end, _ = strconv.ParseInt(parts[1], 10, 64)
			}
			if start < 0 || end >= int64(len(archive)) || end < start {
				return &http.Response{
					StatusCode: http.StatusRequestedRangeNotSatisfiable,
					Body:       io.NopCloser(bytes.NewReader(nil)),
					Header:     make(http.Header),
				}, nil
			}
			slice := archive[start : end+1]
			h := make(http.Header)
			h.Set("Content-Length", strconv.Itoa(len(slice)))
			h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(archive)))
			return &http.Response{
				StatusCode:    http.StatusPartialContent,
				ContentLength: int64(len(slice)),
				Header:        h,
				Body:          io.NopCloser(bytes.NewReader(slice)),
			}, nil
		}
		h := make(http.Header)
		h.Set("Content-Length", strconv.Itoa(len(archive)))
		return &http.Response{
			StatusCode:    http.StatusOK,
			ContentLength: int64(len(archive)),
			Header:        h,
			Body:          io.NopCloser(bytes.NewReader(archive)),
		}, nil
	}
}

func buildTestU2NetPayload() []byte {
	var graph []byte
	graph = append(graph, pbBytesField(11, pbValueInfo("input.1", 1, []pbDim{{val: 1}, {val: 3}, {val: 320}, {val: 320}}))...)
	graph = append(graph, pbBytesField(12, pbValueInfo("output", 1, []pbDim{{val: 1}, {val: 1}, {val: 320}, {val: 320}}))...)
	return pbModel(graph)
}

func TestFetchAIModelAndRuntimeSuccessAndChecksumMismatch(t *testing.T) {
	modelPayload := buildTestU2NetPayload()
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

	// Non-HTTPS rejected when using default client
	if _, err := FetchAIModelAndRuntime(context.Background(), badDir, ModelFetcherConfig{
		ModelURL: "http://example.invalid/u2netp.onnx",
		SkipORT:  true,
	}, nil); !errors.Is(err, ErrDownloadFailed) {
		t.Fatalf("expected ErrDownloadFailed for non-https URL, got %v", err)
	}

	// ResolveAIModelComponentsIn & ResolveAIModelPathsIn prioritize sharedToolsDir and support flat or models/ layout
	sharedDir := t.TempDir()
	dataOnlyDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(sharedDir, "models"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dataOnlyDir, "models"), 0o755); err != nil {
		t.Fatal(err)
	}
	sharedModel := filepath.Join(sharedDir, "u2netp.onnx")
	primaryRTName, err := PlatformONNXRuntimeLibraryName()
	if err != nil {
		t.Fatalf("PlatformONNXRuntimeLibraryName: %v", err)
	}
	sharedRT := filepath.Join(sharedDir, primaryRTName)
	dataModel := filepath.Join(dataOnlyDir, "models", "u2netp.onnx")
	_ = os.WriteFile(sharedModel, []byte("m1"), 0o644)
	_ = os.WriteFile(sharedRT, []byte("rt"), 0o644)
	_ = os.WriteFile(dataModel, []byte("m2"), 0o644)

	gotModel, gotRT, err := ResolveAIModelPathsIn(sharedDir, dataOnlyDir, "", "")
	if err != nil {
		t.Fatalf("ResolveAIModelPathsIn: %v", err)
	}
	if gotModel != sharedModel || gotRT != sharedRT {
		t.Fatalf("ResolveAIModelPathsIn = (%q, %q), want (%q, %q)", gotModel, gotRT, sharedModel, sharedRT)
	}

	// Partial state: model only -> ErrMissingAIModel, but ResolveAIModelComponentsIn returns modelPath
	partialDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(partialDir, "u2netp.onnx"), []byte("m"), 0o644)
	pm, prt := ResolveAIModelComponentsIn(partialDir, t.TempDir(), "", "")
	if pm == "" || prt != "" {
		t.Fatalf("expected model only, got (%q, %q)", pm, prt)
	}
	if _, _, err := ResolveAIModelPathsIn(partialDir, t.TempDir(), "", ""); !errors.Is(err, ErrMissingAIModel) {
		t.Fatalf("expected ErrMissingAIModel, got %v", err)
	}
}

func TestFetchAIModelMirrorFallbackAndValidation(t *testing.T) {
	modelPayload := buildTestU2NetPayload()
	var hits []string
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			hits = append(hits, r.URL.Host)
			if r.URL.Host == "huggingface.co" {
				return &http.Response{
					StatusCode: http.StatusServiceUnavailable,
					Body:       io.NopCloser(bytes.NewReader(nil)),
					Header:     make(http.Header),
				}, nil
			}
			return &http.Response{
				StatusCode:    http.StatusOK,
				ContentLength: int64(len(modelPayload)),
				Body:          io.NopCloser(bytes.NewReader(modelPayload)),
				Header:        make(http.Header),
			}, nil
		}),
	}

	targetDir := t.TempDir()
	gotPath, err := FetchAIModel(context.Background(), targetDir, ModelFetcherConfig{HTTPClient: client}, nil)
	if err != nil {
		t.Fatalf("FetchAIModel mirror fallback: %v", err)
	}
	if gotPath != filepath.Join(targetDir, "u2netp.onnx") {
		t.Fatalf("gotPath = %q", gotPath)
	}
	if len(hits) < 2 || hits[0] != "huggingface.co" || hits[len(hits)-1] != "github.com" {
		t.Fatalf("expected HF -> GitHub fallback, got hits=%v", hits)
	}

	// HTML error page masquerading as 200 OK must be rejected cleanly
	htmlClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("<!DOCTYPE html><html><body>Rate limited</body></html>")),
				Header:     make(http.Header),
			}, nil
		}),
	}
	if _, err := FetchAIModel(context.Background(), t.TempDir(), ModelFetcherConfig{
		ModelURL:   "https://example.invalid/u2netp.onnx",
		HTTPClient: htmlClient,
	}, nil); !errors.Is(err, ErrDownloadFailed) {
		t.Fatalf("expected ErrDownloadFailed for HTML payload, got %v", err)
	}

	// Canceled context must leave no temp files behind
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelDir := t.TempDir()
	if _, err := FetchAIModel(ctx, cancelDir, ModelFetcherConfig{HTTPClient: client}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if entries, _ := os.ReadDir(cancelDir); len(entries) != 0 {
		t.Fatalf("expected empty dir on cancel, got %d entries", len(entries))
	}
}

func TestFetchONNXRuntimeRangeAndFullZipFallback(t *testing.T) {
	machoLib := append([]byte{0xCF, 0xFA, 0xED, 0xFE}, bytes.Repeat([]byte{0x90}, 1024)...)
	elfLib := append([]byte{0x7F, 'E', 'L', 'F'}, bytes.Repeat([]byte{0x01}, 1024)...)
	peLib := append([]byte{'M', 'Z'}, bytes.Repeat([]byte{0x02}, 1024)...)
	companionSO := []byte{0x7F, 'E', 'L', 'F', 0x02, 0x01}

	archive := buildTestZIP(t, map[string][]byte{
		"runtimes/osx-arm64/native/libonnxruntime.dylib":                 machoLib,
		"runtimes/linux-x64/native/libonnxruntime.so":                    elfLib,
		"runtimes/linux-x64/native/libonnxruntime_providers_shared.so":   companionSO,
		"runtimes/win-amd64/native/onnxruntime.dll":                      peLib,
		"runtimes/win-x64/native/onnxruntime.dll":                        peLib,
		"runtimes/win-x64/native/onnxruntime_providers_shared.dll":       peLib,
		"runtimes/unrelated-huge-blob.bin":                               bytes.Repeat([]byte{'X'}, 64*1024),
	})

	sum := sha256.Sum256(machoLib)
	machoSHA := hex.EncodeToString(sum[:])

	// 1. Range 206 Partial Content extraction (darwin/arm64)
	rangeClient := &http.Client{Transport: serveBytesWithRange(archive, true)}
	outDarwin := t.TempDir()
	gotDarwin, err := FetchONNXRuntime(context.Background(), outDarwin, ModelFetcherConfig{
		RuntimeNuGetURL:       "https://api.nuget.org/mock.nupkg",
		ExpectedRuntimeSHA256: machoSHA,
		HTTPClient:            rangeClient,
		GOOS:                  "darwin",
		GOARCH:                "arm64",
	}, nil)
	if err != nil {
		t.Fatalf("FetchONNXRuntime(darwin/arm64, Range): %v", err)
	}
	gotBytes, err := os.ReadFile(gotDarwin)
	if err != nil || !bytes.Equal(gotBytes, machoLib) {
		t.Fatalf("darwin lib mismatch: err=%v len=%d", err, len(gotBytes))
	}

	// 2. Full-ZIP 200 OK fallback (linux/amd64 + companion .so)
	fullClient := &http.Client{Transport: serveBytesWithRange(archive, false)}
	outLinux := t.TempDir()
	gotLinux, err := FetchONNXRuntime(context.Background(), outLinux, ModelFetcherConfig{
		RuntimeNuGetURL: "https://api.nuget.org/mock.nupkg",
		HTTPClient:      fullClient,
		GOOS:            "linux",
		GOARCH:          "amd64",
	}, nil)
	if err != nil {
		t.Fatalf("FetchONNXRuntime(linux/amd64, 200 fallback): %v", err)
	}
	if _, err := os.Stat(gotLinux); err != nil {
		t.Fatalf("missing primary linux lib: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outLinux, "libonnxruntime_providers_shared.so")); err != nil {
		t.Fatalf("missing companion linux lib: %v", err)
	}

	// 3. Windows Range extraction + companion DLL
	outWin := t.TempDir()
	gotWin, err := FetchONNXRuntime(context.Background(), outWin, ModelFetcherConfig{
		RuntimeNuGetURL: "https://api.nuget.org/mock.nupkg",
		HTTPClient:      rangeClient,
		GOOS:            "windows",
		GOARCH:          "amd64",
	}, nil)
	if err != nil {
		t.Fatalf("FetchONNXRuntime(windows/amd64): %v", err)
	}
	if filepath.Base(gotWin) != "onnxruntime.dll" {
		t.Fatalf("gotWin = %q", gotWin)
	}
	if _, err := os.Stat(filepath.Join(outWin, "onnxruntime_providers_shared.dll")); err != nil {
		t.Fatalf("missing companion win dll: %v", err)
	}

	// 4. Reject invalid magic header
	badMagicZip := buildTestZIP(t, map[string][]byte{
		"runtimes/osx-arm64/native/libonnxruntime.dylib": []byte("NOT-A-MACHO-BINARY"),
	})
	if _, err := FetchONNXRuntime(context.Background(), t.TempDir(), ModelFetcherConfig{
		RuntimeNuGetURL: "https://api.nuget.org/bad.nupkg",
		HTTPClient:      &http.Client{Transport: serveBytesWithRange(badMagicZip, true)},
		GOOS:            "darwin",
		GOARCH:          "arm64",
	}, nil); !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("expected ErrUnsupportedFormat for invalid binary magic, got %v", err)
	}

	// 5. Reject checksum mismatch
	if _, err := FetchONNXRuntime(context.Background(), t.TempDir(), ModelFetcherConfig{
		RuntimeNuGetURL:       "https://api.nuget.org/mock.nupkg",
		ExpectedRuntimeSHA256: "0000000000000000000000000000000000000000000000000000000000000000",
		HTTPClient:            rangeClient,
		GOOS:                  "darwin",
		GOARCH:                "arm64",
	}, nil); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch, got %v", err)
	}
}

func TestModelManagerListDeleteAndPreset(t *testing.T) {
	dir := t.TempDir()
	modelsDir := filepath.Join(dir, "models")
	if err := os.MkdirAll(modelsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	miganPath := filepath.Join(modelsDir, "migan.onnx")
	if err := os.WriteFile(miganPath, []byte("dummy-migan"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := resolveInpaintPresetFile(dir, "", "", InpaintPresetMIGAN); got != miganPath {
		t.Fatalf("resolveInpaintPresetFile(migan) = %q, want %q", got, miganPath)
	}

	p := filepath.Join(modelsDir, "u2netp.onnx")
	if err := os.WriteFile(p, []byte("dummy-onnx"), 0o644); err != nil {
		t.Fatal(err)
	}
	list := ListInstalledAIModels(dir, "", "", "", "")
	if len(list) != 2 {
		t.Fatalf("expected 2 installed models, got %+v", list)
	}
	if err := DeleteAIModelFile(p); err != nil {
		t.Fatalf("DeleteAIModelFile: %v", err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("expected model deleted, stat err=%v", err)
	}
}
