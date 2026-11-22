package imgproc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/amikos-tech/pure-onnx/ort"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

const (
	DefaultU2NetModelURL    = "https://huggingface.co/tomjackson2023/rembg/resolve/main/u2netp.onnx"
	DefaultU2NetModelSHA256 = "" // Optional pinned digest; verified when non-empty.
	MaxModelDownloadBytes   = 64 << 20
)

// ModelFetcherConfig allows tests to inject a local httptest URL and skip ORT bootstrap.
type ModelFetcherConfig struct {
	ModelURL       string
	ExpectedSHA256 string
	SkipORT        bool
	HTTPClient     *http.Client
}

// ResolveAIModelPaths locates the U2-Net ONNX model and ONNX Runtime shared library.
// It checks explicit overrides first, then the host's shared tools directory
// (<shared_tools_dir>/models), then <dataDir>/models.
// Returns ErrMissingAIModel if either is not present on disk.
func ResolveAIModelPaths(dataDir, customModel, customRuntime string) (modelPath string, runtimePath string, err error) {
	sharedDir := pluginapi.NewSharedTools(nil).SharedToolsDir()
	searchRoots := make([]string, 0, 2)
	if sharedDir != "" {
		searchRoots = append(searchRoots, sharedDir)
	}
	if dataDir != "" && dataDir != sharedDir {
		searchRoots = append(searchRoots, dataDir)
	}

	if customModel != "" {
		if st, err := os.Stat(customModel); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
			modelPath = customModel
		}
	}
	if modelPath == "" {
		for _, root := range searchRoots {
			cand := filepath.Join(root, "models", "u2netp.onnx")
			if st, err := os.Stat(cand); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
				modelPath = cand
				break
			}
		}
	}
	if modelPath == "" {
		return "", "", ErrMissingAIModel
	}

	if customRuntime != "" {
		if st, err := os.Stat(customRuntime); err == nil && st.Mode().IsRegular() {
			runtimePath = customRuntime
		}
	}
	if runtimePath == "" {
		for _, root := range searchRoots {
			cacheDir := filepath.Join(root, "models")
			if libPath, err := ort.EnsureOnnxRuntimeSharedLibrary(
				ort.WithBootstrapCacheDir(cacheDir),
				ort.WithBootstrapDisableDownload(true),
			); err == nil && libPath != "" {
				runtimePath = libPath
				break
			}
		}
	}
	if runtimePath == "" {
		return modelPath, "", ErrMissingAIModel
	}
	return modelPath, runtimePath, nil
}

// FetchAIModelAndRuntime downloads u2netp.onnx (~4.7 MB) and bootstraps the
// platform ONNX Runtime library into <dataDir>/models/.
func FetchAIModelAndRuntime(
	ctx context.Context,
	dataDir string,
	cfg ModelFetcherConfig,
	progress func(done, total float64, msg string),
) (string, error) {
	if dataDir == "" {
		return "", ErrInvalidOutputDir
	}
	modelsDir := filepath.Join(dataDir, "models")
	if err := os.MkdirAll(modelsDir, 0o755); err != nil {
		return "", err
	}

	if !cfg.SkipORT {
		if progress != nil {
			progress(10, 100, "Downloading ONNX Runtime...")
		}
		if _, err := ort.EnsureOnnxRuntimeSharedLibrary(ort.WithBootstrapCacheDir(modelsDir)); err != nil {
			return "", fmt.Errorf("%w: %v", ErrDownloadFailed, err)
		}
	}

	modelURL := cfg.ModelURL
	if modelURL == "" {
		modelURL = DefaultU2NetModelURL
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}

	if progress != nil {
		progress(35, 100, "Downloading u2netp.onnx (~4.7 MB)...")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelURL, nil)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("%w: HTTP %d", ErrDownloadFailed, resp.StatusCode)
	}

	tmp, err := os.CreateTemp(modelsDir, "u2netp-*.onnx.tmp")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		_ = tmp.Close()
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	totalBytes := resp.ContentLength
	var written int64
	buf := make([]byte, 32*1024)
	limited := io.LimitReader(resp.Body, MaxModelDownloadBytes+1)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, rerr := limited.Read(buf)
		if n > 0 {
			written += int64(n)
			if written > MaxModelDownloadBytes {
				return "", fmt.Errorf("%w: model exceeds size limit", ErrDownloadFailed)
			}
			if _, werr := tmp.Write(buf[:n]); werr != nil {
				return "", werr
			}
			_, _ = hasher.Write(buf[:n])
			if progress != nil && totalBytes > 0 {
				pct := 35 + 60*(float64(written)/float64(totalBytes))
				progress(min(95, pct), 100, fmt.Sprintf("Downloading u2netp.onnx (%.1f MB)...", float64(written)/(1024*1024)))
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", fmt.Errorf("%w: %v", ErrDownloadFailed, rerr)
		}
	}

	if cfg.ExpectedSHA256 != "" {
		got := hex.EncodeToString(hasher.Sum(nil))
		if got != cfg.ExpectedSHA256 {
			return "", ErrChecksumMismatch
		}
	}

	if err := tmp.Sync(); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}

	finalPath := filepath.Join(modelsDir, "u2netp.onnx")
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return "", err
	}
	cleanupTmp = false

	if progress != nil {
		progress(100, 100, "AI model ready")
	}
	return finalPath, nil
}
