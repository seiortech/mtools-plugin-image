package imgproc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/amikos-tech/pure-onnx/ort"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

func safeHTTPClient(base *http.Client) *http.Client {
	if base != nil {
		return base
	}
	tr := &http.Transport{
		ResponseHeaderTimeout: 30 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
	}
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 8 {
				return fmt.Errorf("%w: too many redirects", ErrDownloadFailed)
			}
			if !strings.EqualFold(req.URL.Scheme, "https") {
				return fmt.Errorf("%w: redirect downgraded from https", ErrDownloadFailed)
			}
			host := req.URL.Hostname()
			if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()) {
				return fmt.Errorf("%w: blocked redirect to local host", ErrDownloadFailed)
			}
			if strings.EqualFold(host, "localhost") {
				return fmt.Errorf("%w: blocked redirect to localhost", ErrDownloadFailed)
			}
			return nil
		},
	}
}

func doHTTPWithRetry(ctx context.Context, client *http.Client, makeReq func() (*http.Request, error)) (*http.Response, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		req, err := makeReq()
		if err != nil {
			return nil, fmt.Errorf("%w: %s", ErrDownloadFailed, pluginapi.RedactString(err.Error()))
		}
		resp, err := client.Do(req)
		if err == nil {
			if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode < 500 {
				return resp, nil
			}
			lastErr = fmt.Errorf("%w: HTTP %d", ErrDownloadFailed, resp.StatusCode)
			_ = resp.Body.Close()
		} else {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, err
			}
			lastErr = fmt.Errorf("%w: %s", ErrDownloadFailed, pluginapi.RedactString(err.Error()))
		}
		if attempt < 2 {
			backoff := time.Duration(250*(1<<attempt)) * time.Millisecond
			t := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				t.Stop()
				return nil, ctx.Err()
			case <-t.C:
			}
		}
	}
	return nil, lastErr
}

// FetchAIModel downloads u2netp.onnx (~4.7 MB) directly into <targetDir>/u2netp.onnx.
// When cfg.ModelURL is empty, it tries DefaultU2NetModelURL and falls back to FallbackU2NetModelURL.
func FetchAIModel(
	ctx context.Context,
	targetDir string,
	cfg ModelFetcherConfig,
	progress func(done, total float64, msg string),
) (string, error) {
	if targetDir == "" {
		return "", ErrInvalidOutputDir
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", err
	}

	urls := []string{DefaultU2NetModelURL, FallbackU2NetModelURL}
	if strings.TrimSpace(cfg.ModelURL) != "" {
		urls = []string{strings.TrimSpace(cfg.ModelURL)}
	}
	for _, u := range urls {
		if err := validateDownloadURL(u, cfg.HTTPClient == nil); err != nil {
			return "", err
		}
	}

	client := safeHTTPClient(cfg.HTTPClient)
	logger := pluginapi.LoggerFromContext(ctx)

	var lastErr error
	for idx, u := range urls {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		logger.Info("downloading AI segmentation model", "component", "models", "attempt", idx+1, "url", pluginapi.RedactURL(u))
		finalPath, err := downloadModelFromURL(ctx, client, u, targetDir, cfg.ExpectedSHA256, progress)
		if err == nil {
			logger.Info("AI segmentation model ready", "component", "models", "file", filepath.Base(finalPath))
			return finalPath, nil
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrChecksumMismatch) {
			return "", err
		}
		logger.Warn("AI segmentation model mirror failed", "component", "models", "attempt", idx+1, "error", pluginapi.RedactString(err.Error()))
		lastErr = err
	}
	return "", lastErr
}

func downloadModelFromURL(
	ctx context.Context,
	client *http.Client,
	modelURL, targetDir, expectedSHA256 string,
	progress func(done, total float64, msg string),
) (string, error) {
	return downloadNamedModelFromURL(
		ctx, client, modelURL, targetDir, "u2netp.onnx", expectedSHA256, MaxModelDownloadBytes,
		func(tmpPath string) error {
			_, verr := inspectONNXModelIO(tmpPath)
			return verr
		},
		progress,
	)
}

func downloadNamedModelFromURL(
	ctx context.Context,
	client *http.Client,
	modelURL, targetDir, fileName, expectedSHA256 string,
	maxBytes int64,
	validateFn func(string) error,
	progress func(done, total float64, msg string),
) (string, error) {
	if progress != nil {
		progress(10, 100, fmt.Sprintf("Downloading %s...", fileName))
	}
	resp, err := doHTTPWithRetry(ctx, client, func() (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodGet, modelURL, nil)
	})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("%w: HTTP %d", ErrDownloadFailed, resp.StatusCode)
	}

	tmp, err := os.CreateTemp(targetDir, strings.TrimSuffix(fileName, ".onnx")+"-*.onnx.tmp")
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
	var headBuf []byte
	buf := make([]byte, 32*1024)
	limited := io.LimitReader(resp.Body, maxBytes+1)
	var lastEmit time.Time
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, rerr := limited.Read(buf)
		if n > 0 {
			if len(headBuf) < 256 {
				take := min(256-len(headBuf), n)
				headBuf = append(headBuf, buf[:take]...)
			}
			written += int64(n)
			if written > maxBytes {
				return "", fmt.Errorf("%w: model exceeds size limit", ErrDownloadFailed)
			}
			if _, werr := tmp.Write(buf[:n]); werr != nil {
				return "", werr
			}
			_, _ = hasher.Write(buf[:n])
			if progress != nil && time.Since(lastEmit) >= 100*time.Millisecond {
				lastEmit = time.Now()
				pct := 50.0
				if totalBytes > 0 {
					pct = 10 + 85*(float64(written)/float64(totalBytes))
				}
				progress(min(95, pct), 100, fmt.Sprintf("Downloading %s (%.1f MB)...", fileName, float64(written)/(1024*1024)))
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", fmt.Errorf("%w: %s", ErrDownloadFailed, pluginapi.RedactString(rerr.Error()))
		}
	}

	if written == 0 {
		return "", fmt.Errorf("%w: empty model response", ErrDownloadFailed)
	}
	trimmedHead := strings.ToLower(strings.TrimSpace(string(headBuf)))
	if strings.HasPrefix(trimmedHead, "<!doctype") || strings.HasPrefix(trimmedHead, "<html") {
		return "", fmt.Errorf("%w: unexpected HTML response instead of ONNX model", ErrDownloadFailed)
	}

	if expectedSHA256 != "" {
		got := hex.EncodeToString(hasher.Sum(nil))
		if !strings.EqualFold(got, expectedSHA256) {
			return "", ErrChecksumMismatch
		}
	}

	if err := tmp.Chmod(0o644); err != nil {
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}

	if validateFn != nil {
		if err := validateFn(tmpPath); err != nil {
			return "", err
		}
	}

	finalPath := filepath.Join(targetDir, fileName)
	if err := replaceFileAtomic(tmpPath, finalPath); err != nil {
		return "", err
	}
	cleanupTmp = false

	if progress != nil {
		progress(100, 100, "AI model ready")
	}
	return finalPath, nil
}

// FetchInpaintModel downloads an ONNX inpainting model (lama_fp32.onnx or migan.onnx)
// and validates its float32 or uint8 I/O schema before atomic commit.
func FetchInpaintModel(
	ctx context.Context,
	targetDir string,
	preset InpaintModelPreset,
	cfg ModelFetcherConfig,
	progress func(done, total float64, msg string),
) (string, error) {
	if targetDir == "" {
		return "", ErrInvalidOutputDir
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", err
	}

	fileName := "lama_fp32.onnx"
	urls := []string{DefaultLaMaModelURL, FallbackLaMaModelURL}
	if preset == InpaintPresetMIGAN {
		fileName = "migan.onnx"
		urls = []string{DefaultMIGANModelURL, FallbackMIGANModelURL}
	}
	if strings.TrimSpace(cfg.ModelURL) != "" {
		urls = []string{strings.TrimSpace(cfg.ModelURL)}
	}
	for _, u := range urls {
		if err := validateDownloadURL(u, cfg.HTTPClient == nil); err != nil {
			return "", err
		}
	}

	client := safeHTTPClient(cfg.HTTPClient)
	logger := pluginapi.LoggerFromContext(ctx)

	var lastErr error
	for idx, u := range urls {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		logger.Info("downloading inpaint model", "component", "models", "preset", string(preset), "attempt", idx+1, "url", pluginapi.RedactURL(u))
		finalPath, err := downloadNamedModelFromURL(
			ctx, client, u, targetDir, fileName, cfg.ExpectedSHA256, MaxInpaintModelDownloadBytes,
			func(tmpPath string) error {
				_, verr := inspectONNXInpaintIO(tmpPath)
				return verr
			},
			progress,
		)
		if err == nil {
			logger.Info("inpaint model ready", "component", "models", "file", filepath.Base(finalPath))
			return finalPath, nil
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrChecksumMismatch) {
			return "", err
		}
		logger.Warn("inpaint model mirror failed", "component", "models", "attempt", idx+1, "error", pluginapi.RedactString(err.Error()))
		lastErr = err
	}
	return "", lastErr
}

// FetchInpaintModelAndRuntimePaths ensures both the requested inpainting ONNX model and the ONNX Runtime
// shared library are installed, skipping whichever component is already resolved.
func FetchInpaintModelAndRuntimePaths(
	ctx context.Context,
	sharedToolsDir, dataDir, customModel, customRuntime string,
	preset InpaintModelPreset,
	cfg ModelFetcherConfig,
	progress func(done, total float64, msg string),
) (modelPath string, runtimePath string, err error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	targetRoot := strings.TrimSpace(sharedToolsDir)
	if targetRoot == "" {
		targetRoot = strings.TrimSpace(dataDir)
	}
	if targetRoot == "" {
		return "", "", ErrInvalidOutputDir
	}
	modelsDir := filepath.Join(targetRoot, "models")
	if err := os.MkdirAll(modelsDir, 0o755); err != nil {
		return "", "", err
	}

	_, runtimePath = ResolveInpaintModelComponentsIn(sharedToolsDir, dataDir, customModel, customRuntime)
	modelPath = resolveInpaintPresetFile(sharedToolsDir, dataDir, customModel, preset)

	ortDownloaded := false
	if !cfg.SkipORT && runtimePath == "" {
		ortDownloaded = true
		runtimePath, err = FetchONNXRuntime(ctx, modelsDir, cfg, func(done, total float64, msg string) {
			if progress != nil && total > 0 {
				progress((done/total)*40, 100, msg)
			}
		})
		if err != nil {
			return "", "", err
		}
	}

	if modelPath == "" {
		base := 0.0
		span := 100.0
		if ortDownloaded {
			base = 40.0
			span = 60.0
		}
		modelPath, err = FetchInpaintModel(ctx, modelsDir, preset, cfg, func(done, total float64, msg string) {
			if progress != nil && total > 0 {
				progress(base+(done/total)*span, 100, msg)
			}
		})
		if err != nil {
			return "", "", err
		}
	}

	if progress != nil {
		progress(100, 100, "AI inpaint model ready")
	}
	return modelPath, runtimePath, nil
}

// FetchONNXRuntime downloads and extracts the platform ONNX Runtime shared library
// directly into targetDir. It uses HTTP Byte-Range ZIP extraction against the official
// Microsoft.ML.OnnxRuntime NuGet package (~5-11 MB for the current OS/arch), with
// full-ZIP fallback when Range is unsupported and pure-onnx ORT bootstrap fallback.
func FetchONNXRuntime(
	ctx context.Context,
	targetDir string,
	cfg ModelFetcherConfig,
	progress func(done, total float64, msg string),
) (string, error) {
	if targetDir == "" {
		return "", ErrInvalidOutputDir
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	spec, err := platformONNXRuntimeSpec(cfg.GOOS, cfg.GOARCH)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", err
	}

	nugetURL := strings.TrimSpace(cfg.RuntimeNuGetURL)
	if nugetURL == "" {
		nugetURL = DefaultONNXRuntimeNuGetURL
	}
	if err := validateDownloadURL(nugetURL, cfg.HTTPClient == nil); err != nil {
		return "", err
	}

	client := safeHTTPClient(cfg.HTTPClient)
	logger := pluginapi.LoggerFromContext(ctx)

	if progress != nil {
		progress(5, 100, "Connecting to ONNX Runtime package...")
	}

	logger.Info("downloading ONNX runtime", "component", "models", "url", pluginapi.RedactURL(nugetURL))
	primaryPath, err := fetchONNXRuntimeFromNuGet(ctx, client, nugetURL, targetDir, spec, cfg.ExpectedRuntimeSHA256, progress)
	if err == nil {
		logger.Info("ONNX runtime ready", "component", "models", "file", filepath.Base(primaryPath))
		if progress != nil {
			progress(100, 100, "ONNX Runtime ready")
		}
		return primaryPath, nil
	}
	logger.Warn("NuGet ONNX runtime fetch failed", "component", "models", "error", pluginapi.RedactString(err.Error()))
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrChecksumMismatch) {
		return "", err
	}

	// Secondary fallback: pure-onnx GitHub bootstrap (when using default production URL/client).
	if cfg.RuntimeNuGetURL == "" && cfg.HTTPClient == nil {
		if progress != nil {
			progress(50, 100, "Trying fallback ONNX Runtime source...")
		}
		if libPath, ortErr := ort.EnsureOnnxRuntimeSharedLibrary(ort.WithBootstrapCacheDir(targetDir)); ortErr == nil && libPath != "" {
			if progress != nil {
				progress(100, 100, "ONNX Runtime ready")
			}
			return libPath, nil
		}
	}

	return "", err
}

func FetchAIModelAndRuntimePaths(
	ctx context.Context,
	sharedToolsDir, dataDir, customModel, customRuntime string,
	cfg ModelFetcherConfig,
	progress func(done, total float64, msg string),
) (modelPath string, runtimePath string, err error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	targetRoot := strings.TrimSpace(sharedToolsDir)
	if targetRoot == "" {
		targetRoot = strings.TrimSpace(dataDir)
	}
	if targetRoot == "" {
		return "", "", ErrInvalidOutputDir
	}
	modelsDir := filepath.Join(targetRoot, "models")
	if err := os.MkdirAll(modelsDir, 0o755); err != nil {
		return "", "", err
	}

	modelPath, runtimePath = ResolveAIModelComponentsIn(sharedToolsDir, dataDir, customModel, customRuntime)

	ortDownloaded := false
	if !cfg.SkipORT && runtimePath == "" {
		ortDownloaded = true
		runtimePath, err = FetchONNXRuntime(ctx, modelsDir, cfg, func(done, total float64, msg string) {
			if progress != nil && total > 0 {
				progress((done/total)*60, 100, msg)
			}
		})
		if err != nil {
			return "", "", err
		}
	}

	if modelPath == "" {
		base := 0.0
		span := 100.0
		if ortDownloaded {
			base = 60.0
			span = 40.0
		}
		modelPath, err = FetchAIModel(ctx, modelsDir, cfg, func(done, total float64, msg string) {
			if progress != nil && total > 0 {
				progress(base+(done/total)*span, 100, msg)
			}
		})
		if err != nil {
			return "", "", err
		}
	}

	if progress != nil {
		progress(100, 100, "AI model ready")
	}
	return modelPath, runtimePath, nil
}

// FetchAIModelAndRuntime downloads u2netp.onnx (~4.7 MB) and the platform
// ONNX Runtime library into <dataDir>/models/.
func FetchAIModelAndRuntime(
	ctx context.Context,
	dataDir string,
	cfg ModelFetcherConfig,
	progress func(done, total float64, msg string),
) (string, error) {
	modelPath, _, err := FetchAIModelAndRuntimePaths(ctx, "", dataDir, "", "", cfg, progress)
	return modelPath, err
}
