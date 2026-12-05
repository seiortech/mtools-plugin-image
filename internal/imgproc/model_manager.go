package imgproc

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/amikos-tech/pure-onnx/ort"
	"github.com/seiortech/mtools-sdk/pluginapi"
)

const (
	DefaultU2NetModelURL         = "https://huggingface.co/tomjackson2023/rembg/resolve/main/u2netp.onnx"
	FallbackU2NetModelURL        = "https://github.com/danielgatis/rembg/releases/download/v0.0.0/u2netp.onnx"
	DefaultLaMaModelURL          = "https://huggingface.co/Carve/LaMa-ONNX/resolve/main/lama_fp32.onnx"
	FallbackLaMaModelURL         = "https://huggingface.co/imagingforgood/lama-512-onnx/resolve/main/lama_512.onnx"
	DefaultMIGANModelURL         = "https://huggingface.co/andraniksargsyan/migan/resolve/main/migan.onnx"
	FallbackMIGANModelURL        = "https://huggingface.co/imagingforgood/mi-gan-512-onnx/resolve/main/migan.onnx"
	DefaultU2NetModelSHA256      = "" // Optional pinned digest; verified when non-empty.
	DefaultONNXRuntimeVersion    = "1.23.2"
	DefaultONNXRuntimeNuGetURL   = "https://api.nuget.org/v3-flatcontainer/microsoft.ml.onnxruntime/1.23.2/microsoft.ml.onnxruntime.1.23.2.nupkg"

	MaxModelDownloadBytes        = 64 << 20
	MaxInpaintModelDownloadBytes = 256 << 20
	MaxRuntimeExtractBytes       = 128 << 20
	MaxRuntimeArchiveBytes       = 256 << 20
	maxZipCentralDirBytes        = 4 << 20
	zipEOCDTailBytes             = 65536
)

// ModelFetcherConfig allows callers and tests to override URLs, expected digests,
// target platform, or inject a custom HTTPClient.
type ModelFetcherConfig struct {
	ModelURL              string
	ExpectedSHA256        string
	RuntimeNuGetURL       string
	ExpectedRuntimeSHA256 string
	SkipORT               bool
	HTTPClient            *http.Client
	GOOS                  string
	GOARCH                string
}

type onnxRuntimeSpec struct {
	primaryEntry    string
	companionEntry  string
	primaryName     string
	companionName   string
	mode            os.FileMode
	expectedMagic   string // "macho", "elf", "pe"
}

// PlatformONNXRuntimeLibraryName returns the native ONNX Runtime shared library
// filename for the current OS/architecture.
func PlatformONNXRuntimeLibraryName() (string, error) {
	spec, err := platformONNXRuntimeSpec(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return "", err
	}
	return spec.primaryName, nil
}

func platformONNXRuntimeSpec(goos, goarch string) (onnxRuntimeSpec, error) {
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	switch goos {
	case "darwin":
		switch goarch {
		case "arm64":
			return onnxRuntimeSpec{
				primaryEntry:  "runtimes/osx-arm64/native/libonnxruntime.dylib",
				primaryName:   "libonnxruntime.dylib",
				mode:          0o755,
				expectedMagic: "macho",
			}, nil
		case "amd64":
			return onnxRuntimeSpec{
				primaryEntry:  "runtimes/osx-x64/native/libonnxruntime.dylib",
				primaryName:   "libonnxruntime.dylib",
				mode:          0o755,
				expectedMagic: "macho",
			}, nil
		}
	case "linux":
		switch goarch {
		case "arm64":
			return onnxRuntimeSpec{
				primaryEntry:   "runtimes/linux-arm64/native/libonnxruntime.so",
				companionEntry: "runtimes/linux-arm64/native/libonnxruntime_providers_shared.so",
				primaryName:    "libonnxruntime.so",
				companionName:  "libonnxruntime_providers_shared.so",
				mode:           0o755,
				expectedMagic:  "elf",
			}, nil
		case "amd64":
			return onnxRuntimeSpec{
				primaryEntry:   "runtimes/linux-x64/native/libonnxruntime.so",
				companionEntry: "runtimes/linux-x64/native/libonnxruntime_providers_shared.so",
				primaryName:    "libonnxruntime.so",
				companionName:  "libonnxruntime_providers_shared.so",
				mode:           0o755,
				expectedMagic:  "elf",
			}, nil
		}
	case "windows":
		switch goarch {
		case "arm64":
			return onnxRuntimeSpec{
				primaryEntry:   "runtimes/win-arm64/native/onnxruntime.dll",
				companionEntry: "runtimes/win-arm64/native/onnxruntime_providers_shared.dll",
				primaryName:    "onnxruntime.dll",
				companionName:  "onnxruntime_providers_shared.dll",
				mode:           0o644,
				expectedMagic:  "pe",
			}, nil
		case "amd64":
			return onnxRuntimeSpec{
				primaryEntry:   "runtimes/win-x64/native/onnxruntime.dll",
				companionEntry: "runtimes/win-x64/native/onnxruntime_providers_shared.dll",
				primaryName:    "onnxruntime.dll",
				companionName:  "onnxruntime_providers_shared.dll",
				mode:           0o644,
				expectedMagic:  "pe",
			}, nil
		}
	}
	return onnxRuntimeSpec{}, fmt.Errorf("%w: unsupported platform %s/%s", ErrUnsupportedFormat, goos, goarch)
}

func validSharedLibHeader(hdr []byte, kind string) bool {
	switch kind {
	case "macho":
		if len(hdr) < 4 {
			return false
		}
		return bytes.Equal(hdr[:4], []byte{0xCF, 0xFA, 0xED, 0xFE}) || // MH_MAGIC_64 LE
			bytes.Equal(hdr[:4], []byte{0xCE, 0xFA, 0xED, 0xFE}) || // MH_MAGIC LE
			bytes.Equal(hdr[:4], []byte{0xFE, 0xED, 0xFA, 0xCF}) || // MH_MAGIC_64 BE
			bytes.Equal(hdr[:4], []byte{0xCA, 0xFE, 0xBA, 0xBE}) || // FAT_MAGIC
			bytes.Equal(hdr[:4], []byte{0xBE, 0xBA, 0xFE, 0xCA}) // FAT_CIGAM
	case "elf":
		return len(hdr) >= 4 && bytes.Equal(hdr[:4], []byte{0x7F, 'E', 'L', 'F'})
	case "pe":
		return len(hdr) >= 2 && hdr[0] == 'M' && hdr[1] == 'Z'
	default:
		return len(hdr) > 0
	}
}

// ResolveAIModelPaths locates the U2-Net ONNX model and ONNX Runtime shared library.
// It checks explicit overrides first, then the host's shared tools directory
// (<shared_tools_dir>/models and <shared_tools_dir>), then <dataDir>/models and <dataDir>.
func ResolveAIModelPaths(dataDir, customModel, customRuntime string) (modelPath string, runtimePath string, err error) {
	return ResolveAIModelPathsIn("", dataDir, customModel, customRuntime)
}

// ResolveAIModelComponentsIn independently resolves whichever of the U2-Net model and
// ONNX Runtime library are currently installed, returning empty strings for missing pieces.
func ResolveAIModelComponentsIn(sharedToolsDir, dataDir, customModel, customRuntime string) (modelPath string, runtimePath string) {
	sharedDir := strings.TrimSpace(sharedToolsDir)
	if sharedDir == "" {
		sharedDir = pluginapi.NewSharedTools(nil).SharedToolsDir()
	}
	searchRoots := make([]string, 0, 2)
	if sharedDir != "" {
		sharedDir = filepath.Clean(sharedDir)
		searchRoots = append(searchRoots, sharedDir)
	}
	if dataDir != "" {
		cleanData := filepath.Clean(dataDir)
		if cleanData != sharedDir {
			searchRoots = append(searchRoots, cleanData)
		}
	}

	customModel = strings.TrimSpace(customModel)
	if customModel != "" {
		if isRegularNonEmptyFile(customModel) {
			modelPath = customModel
		}
	}
	if modelPath == "" {
		for _, root := range searchRoots {
			for _, cand := range []string{
				filepath.Join(root, "models", "u2netp.onnx"),
				filepath.Join(root, "u2netp.onnx"),
			} {
				if isRegularNonEmptyFile(cand) {
					modelPath = cand
					break
				}
			}
			if modelPath != "" {
				break
			}
		}
	}

	customRuntime = strings.TrimSpace(customRuntime)
	if customRuntime != "" {
		if isRegularNonEmptyFile(customRuntime) {
			runtimePath = customRuntime
		}
	}
	if runtimePath == "" {
		primaryName, _ := PlatformONNXRuntimeLibraryName()
		for _, root := range searchRoots {
			if primaryName != "" {
				for _, cand := range []string{
					filepath.Join(root, "models", primaryName),
					filepath.Join(root, primaryName),
				} {
					if isRegularNonEmptyFile(cand) {
						runtimePath = cand
						break
					}
				}
			}
			if runtimePath != "" {
				break
			}
			for _, cacheDir := range []string{
				filepath.Join(root, "models"),
				root,
			} {
				if libPath, err := ort.EnsureOnnxRuntimeSharedLibrary(
					ort.WithBootstrapCacheDir(cacheDir),
					ort.WithBootstrapDisableDownload(true),
				); err == nil && libPath != "" {
					runtimePath = libPath
					break
				}
			}
			if runtimePath != "" {
				break
			}
		}
	}
	return modelPath, runtimePath
}

func resolveSearchRoots(sharedToolsDir, dataDir string) []string {
	sharedDir := strings.TrimSpace(sharedToolsDir)
	if sharedDir == "" {
		sharedDir = pluginapi.NewSharedTools(nil).SharedToolsDir()
	}
	searchRoots := make([]string, 0, 2)
	if sharedDir != "" {
		sharedDir = filepath.Clean(sharedDir)
		searchRoots = append(searchRoots, sharedDir)
	}
	if dataDir != "" {
		cleanData := filepath.Clean(dataDir)
		if cleanData != sharedDir {
			searchRoots = append(searchRoots, cleanData)
		}
	}
	return searchRoots
}

func resolveONNXRuntimeIn(searchRoots []string, customRuntime string) string {
	customRuntime = strings.TrimSpace(customRuntime)
	if customRuntime != "" && isRegularNonEmptyFile(customRuntime) {
		return customRuntime
	}
	primaryName, _ := PlatformONNXRuntimeLibraryName()
	for _, root := range searchRoots {
		if primaryName != "" {
			for _, cand := range []string{
				filepath.Join(root, "models", primaryName),
				filepath.Join(root, primaryName),
			} {
				if isRegularNonEmptyFile(cand) {
					return cand
				}
			}
		}
		for _, cacheDir := range []string{
			filepath.Join(root, "models"),
			root,
		} {
			if libPath, err := ort.EnsureOnnxRuntimeSharedLibrary(
				ort.WithBootstrapCacheDir(cacheDir),
				ort.WithBootstrapDisableDownload(true),
			); err == nil && libPath != "" {
				return libPath
			}
		}
	}
	return ""
}

// ResolveInpaintModelComponentsIn independently resolves whichever of the inpainting
// ONNX model (lama_fp32.onnx / migan.onnx) and ONNX Runtime library are installed.
func ResolveInpaintModelComponentsIn(sharedToolsDir, dataDir, customModel, customRuntime string) (modelPath string, runtimePath string) {
	searchRoots := resolveSearchRoots(sharedToolsDir, dataDir)
	customModel = strings.TrimSpace(customModel)
	if customModel != "" && isRegularNonEmptyFile(customModel) {
		modelPath = customModel
	}
	if modelPath == "" {
		names := []string{"lama_fp32.onnx", "migan.onnx", "lama_512.onnx"}
		for _, root := range searchRoots {
			for _, name := range names {
				for _, cand := range []string{
					filepath.Join(root, "models", name),
					filepath.Join(root, name),
				} {
					if isRegularNonEmptyFile(cand) {
						modelPath = cand
						break
					}
				}
				if modelPath != "" {
					break
				}
			}
			if modelPath != "" {
				break
			}
		}
	}
	runtimePath = resolveONNXRuntimeIn(searchRoots, customRuntime)
	return modelPath, runtimePath
}

// ResolveInpaintModelPathsIn resolves both the inpainting ONNX model and ONNX Runtime path.
func ResolveInpaintModelPathsIn(sharedToolsDir, dataDir, customModel, customRuntime string) (modelPath string, runtimePath string, err error) {
	modelPath, runtimePath = ResolveInpaintModelComponentsIn(sharedToolsDir, dataDir, customModel, customRuntime)
	if modelPath == "" || runtimePath == "" {
		return modelPath, runtimePath, ErrMissingInpaintModel
	}
	return modelPath, runtimePath, nil
}

// ResolveAIModelPathsIn resolves AI model and ONNX Runtime paths using an explicit sharedToolsDir
// before falling back to pluginapi.NewSharedTools(nil).SharedToolsDir() and dataDir.
func ResolveAIModelPathsIn(sharedToolsDir, dataDir, customModel, customRuntime string) (modelPath string, runtimePath string, err error) {
	modelPath, runtimePath = ResolveAIModelComponentsIn(sharedToolsDir, dataDir, customModel, customRuntime)
	if modelPath == "" || runtimePath == "" {
		return modelPath, runtimePath, ErrMissingAIModel
	}
	return modelPath, runtimePath, nil
}

func isRegularNonEmptyFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular() && st.Size() > 0
}

func validateDownloadURL(rawURL string, requireHTTPS bool) error {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("%w: invalid download URL", ErrDownloadFailed)
	}
	if requireHTTPS && !strings.EqualFold(parsed.Scheme, "https") {
		return fmt.Errorf("%w: download URL must use https", ErrDownloadFailed)
	}
	return nil
}

// InstalledAIModelInfo describes an installed ONNX model or runtime library on disk.
type InstalledAIModelInfo struct {
	Kind      string // "u2net", "migan", "lama", "ort"
	Name      string
	Path      string
	SizeBytes int64
}

// ListInstalledAIModels returns all discovered segmentation, inpainting, and ORT files.
func ListInstalledAIModels(sharedToolsDir, dataDir, customSeg, customInpaint, customRT string) []InstalledAIModelInfo {
	roots := resolveSearchRoots(sharedToolsDir, dataDir)
	seen := make(map[string]struct{})
	var out []InstalledAIModelInfo
	add := func(kind, p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		st, err := os.Stat(p)
		if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 {
			return
		}
		key := caseFoldPath(p)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, InstalledAIModelInfo{
			Kind:      kind,
			Name:      filepath.Base(p),
			Path:      p,
			SizeBytes: st.Size(),
		})
	}

	if customSeg != "" {
		add("u2net", customSeg)
	}
	if customInpaint != "" {
		add("inpaint", customInpaint)
	}
	if customRT != "" {
		add("ort", customRT)
	}
	for _, root := range roots {
		for _, sub := range []string{"models", ""} {
			dir := root
			if sub != "" {
				dir = filepath.Join(root, sub)
			}
			add("u2net", filepath.Join(dir, "u2netp.onnx"))
			add("u2net", filepath.Join(dir, "isnet-general-use.onnx"))
			add("migan", filepath.Join(dir, "migan.onnx"))
			add("lama", filepath.Join(dir, "lama_fp32.onnx"))
			add("lama", filepath.Join(dir, "lama_512.onnx"))
			if spec, err := platformONNXRuntimeSpec(runtime.GOOS, runtime.GOARCH); err == nil {
				add("ort", filepath.Join(dir, spec.primaryName))
			}
		}
		add("sdcpp", filepath.Join(root, "models", "sdcpp", sdcliBinaryName()))
		promptDir := filepath.Join(root, "models", "prompt")
		if entries, err := os.ReadDir(promptDir); err == nil {
			for _, ent := range entries {
				if !ent.IsDir() {
					continue
				}
				subDir := filepath.Join(promptDir, ent.Name())
				if files, ferr := os.ReadDir(subDir); ferr == nil {
					for _, f := range files {
						if !f.IsDir() && !strings.HasSuffix(f.Name(), ".tmp") {
							add("prompt", filepath.Join(subDir, f.Name()))
						}
					}
				}
			}
		}
	}
	return out
}

// DeleteAIModelFile unloads active ONNX sessions (unlocking DLLs on Windows) and removes path.
func DeleteAIModelFile(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return ErrInvalidOutputDir
	}
	CloseAISession()
	return os.Remove(path)
}

func resolveInpaintPresetFile(sharedToolsDir, dataDir, customModel string, preset InpaintModelPreset) string {
	if customModel = strings.TrimSpace(customModel); customModel != "" && isRegularNonEmptyFile(customModel) {
		return customModel
	}
	fileName := "lama_fp32.onnx"
	if preset == InpaintPresetMIGAN {
		fileName = "migan.onnx"
	}
	for _, root := range resolveSearchRoots(sharedToolsDir, dataDir) {
		for _, cand := range []string{
			filepath.Join(root, "models", fileName),
			filepath.Join(root, fileName),
		} {
			if isRegularNonEmptyFile(cand) {
				return cand
			}
		}
	}
	return ""
}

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

type zipCDEntry struct {
	name       string
	method     uint16
	crc32      uint32
	compSize   uint64
	uncompSize uint64
	lhOff      uint64
}

func fetchONNXRuntimeFromNuGet(
	ctx context.Context,
	client *http.Client,
	nupkgURL, targetDir string,
	spec onnxRuntimeSpec,
	expectedSHA256 string,
	progress func(done, total float64, msg string),
) (string, error) {
	// 1. Discover archive size (prefer HEAD; fall back to suffix Range probe).
	archiveSize, fullFallbackResp, err := probeArchiveSizeOrFallback(ctx, client, nupkgURL)
	if err != nil {
		return "", err
	}
	if fullFallbackResp != nil {
		defer fullFallbackResp.Body.Close()
		return extractRuntimeFromFullHTTPStream(ctx, fullFallbackResp, targetDir, spec, expectedSHA256, progress)
	}

	// 2. Fetch ZIP EOCD tail via Range; if server ignores Range and returns 200 OK, stream full archive.
	tailLen := min(archiveSize, int64(zipEOCDTailBytes))
	tailStart := archiveSize - tailLen
	tailReq, err := http.NewRequestWithContext(ctx, http.MethodGet, nupkgURL, nil)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}
	tailReq.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", tailStart, archiveSize-1))
	tailResp, err := client.Do(tailReq)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}
	if tailResp.StatusCode == http.StatusOK {
		defer tailResp.Body.Close()
		return extractRuntimeFromFullHTTPStream(ctx, tailResp, targetDir, spec, expectedSHA256, progress)
	}
	if tailResp.StatusCode != http.StatusPartialContent {
		_ = tailResp.Body.Close()
		return "", fmt.Errorf("%w: HTTP %d", ErrDownloadFailed, tailResp.StatusCode)
	}
	tailData, err := io.ReadAll(io.LimitReader(tailResp.Body, zipEOCDTailBytes+1))
	_ = tailResp.Body.Close()
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}

	cdOff, cdSize, err := findZIPEOCD(tailData, archiveSize)
	if err != nil {
		return "", err
	}

	// 3. Fetch ZIP Central Directory via Range.
	cdData, err := fetchHTTPRangeBytes(ctx, client, nupkgURL, int64(cdOff), int64(cdOff+cdSize-1), maxZipCentralDirBytes)
	if err != nil {
		return "", err
	}

	wanted := map[string]bool{spec.primaryEntry: true}
	if spec.companionEntry != "" {
		wanted[spec.companionEntry] = true
	}
	entries, err := parseZIPCentralDirectory(cdData, wanted)
	if err != nil {
		return "", err
	}
	primaryEntry, ok := entries[spec.primaryEntry]
	if !ok {
		return "", fmt.Errorf("%w: package missing %s", ErrDownloadFailed, spec.primaryEntry)
	}

	// 4. Extract companion first (if present) then primary library via exact byte ranges,
	// unloading any loaded ONNX Runtime first so Windows does not lock onnxruntime.dll.
	CloseAISession()
	if spec.companionEntry != "" {
		if compEntry, ok := entries[spec.companionEntry]; ok {
			if err := extractZIPRangeEntry(ctx, client, nupkgURL, archiveSize, compEntry, filepath.Join(targetDir, spec.companionName), spec, "", true, nil); err != nil {
				return "", err
			}
		}
	}
	if err := extractZIPRangeEntry(ctx, client, nupkgURL, archiveSize, primaryEntry, filepath.Join(targetDir, spec.primaryName), spec, expectedSHA256, true, progress); err != nil {
		return "", err
	}
	return filepath.Join(targetDir, spec.primaryName), nil
}

func probeArchiveSizeOrFallback(ctx context.Context, client *http.Client, rawURL string) (int64, *http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, rawURL, nil)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}
	resp, err := client.Do(req)
	if err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 && resp.ContentLength >= 22 && resp.ContentLength <= MaxRuntimeArchiveBytes {
			return resp.ContentLength, nil, nil
		}
		if resp.StatusCode >= 400 && resp.StatusCode != http.StatusMethodNotAllowed && resp.StatusCode != http.StatusNotImplemented {
			return 0, nil, fmt.Errorf("%w: HTTP %d", ErrDownloadFailed, resp.StatusCode)
		}
	}

	// Fallback probe: GET first 1 byte with Range to read Content-Range total size (or stream if 200 OK).
	rReq, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}
	rReq.Header.Set("Range", "bytes=0-0")
	rResp, err := client.Do(rReq)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}
	if rResp.StatusCode == http.StatusOK {
		return 0, rResp, nil
	}
	_ = rResp.Body.Close()
	if rResp.StatusCode != http.StatusPartialContent {
		return 0, nil, fmt.Errorf("%w: HTTP %d", ErrDownloadFailed, rResp.StatusCode)
	}
	total, ok := parseContentRangeTotal(rResp.Header.Get("Content-Range"))
	if !ok || total < 22 || total > MaxRuntimeArchiveBytes {
		return 0, nil, fmt.Errorf("%w: invalid Content-Range", ErrDownloadFailed)
	}
	return total, nil, nil
}

func parseContentRangeTotal(header string) (int64, bool) {
	slash := strings.LastIndexByte(header, '/')
	if slash < 0 {
		return 0, false
	}
	totalStr := strings.TrimSpace(header[slash+1:])
	if totalStr == "" || totalStr == "*" {
		return 0, false
	}
	v, err := strconv.ParseInt(totalStr, 10, 64)
	return v, err == nil && v > 0
}

func fetchHTTPRangeBytes(ctx context.Context, client *http.Client, rawURL string, start, end int64, maxBytes int64) ([]byte, error) {
	if start < 0 || end < start || (end-start+1) > maxBytes {
		return nil, fmt.Errorf("%w: invalid range request bounds", ErrDownloadFailed)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		return nil, fmt.Errorf("%w: HTTP %d (expected 206 Partial Content)", ErrDownloadFailed, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: range response exceeds limit", ErrDownloadFailed)
	}
	return data, nil
}

func findZIPEOCD(tail []byte, archiveSize int64) (cdOff uint64, cdSize uint64, err error) {
	sig := []byte{0x50, 0x4B, 0x05, 0x06}
	for i := len(tail) - 22; i >= 0; i-- {
		if !bytes.Equal(tail[i:i+4], sig) {
			continue
		}
		commentLen := int(binary.LittleEndian.Uint16(tail[i+20 : i+22]))
		if i+22+commentLen != len(tail) {
			continue
		}
		size := uint64(binary.LittleEndian.Uint32(tail[i+12 : i+16]))
		off := uint64(binary.LittleEndian.Uint32(tail[i+16 : i+20]))
		if size == 0 || size == 0xffffffff || off == 0xffffffff || size > maxZipCentralDirBytes || off+size > uint64(archiveSize) {
			continue
		}
		return off, size, nil
	}
	return 0, 0, fmt.Errorf("%w: ZIP end-of-central-directory not found", ErrDownloadFailed)
}

func parseZIPCentralDirectory(cd []byte, wanted map[string]bool) (map[string]zipCDEntry, error) {
	out := make(map[string]zipCDEntry, len(wanted))
	pos := 0
	for pos+46 <= len(cd) {
		if cd[pos] != 0x50 || cd[pos+1] != 0x4B || cd[pos+2] != 0x01 || cd[pos+3] != 0x02 {
			break
		}
		method := binary.LittleEndian.Uint16(cd[pos+10 : pos+12])
		crc := binary.LittleEndian.Uint32(cd[pos+16 : pos+20])
		compSize := uint64(binary.LittleEndian.Uint32(cd[pos+20 : pos+24]))
		uncompSize := uint64(binary.LittleEndian.Uint32(cd[pos+24 : pos+28]))
		nameLen := int(binary.LittleEndian.Uint16(cd[pos+28 : pos+30]))
		extraLen := int(binary.LittleEndian.Uint16(cd[pos+30 : pos+32]))
		commentLen := int(binary.LittleEndian.Uint16(cd[pos+32 : pos+34]))
		lhOff := uint64(binary.LittleEndian.Uint32(cd[pos+42 : pos+46]))
		next := pos + 46 + nameLen + extraLen + commentLen
		if next > len(cd) {
			return nil, fmt.Errorf("%w: truncated ZIP central directory", ErrDownloadFailed)
		}
		name := string(cd[pos+46 : pos+46+nameLen])
		if wanted[name] {
			out[name] = zipCDEntry{
				name:       name,
				method:     method,
				crc32:      crc,
				compSize:   compSize,
				uncompSize: uncompSize,
				lhOff:      lhOff,
			}
		}
		pos = next
	}
	return out, nil
}

func extractZIPRangeEntry(
	ctx context.Context,
	client *http.Client,
	nupkgURL string,
	archiveSize int64,
	entry zipCDEntry,
	finalPath string,
	spec onnxRuntimeSpec,
	expectedSHA256 string,
	validateMagic bool,
	progress func(done, total float64, msg string),
) error {
	if entry.method != 0 && entry.method != 8 {
		return fmt.Errorf("%w: unsupported ZIP compression method %d", ErrDownloadFailed, entry.method)
	}
	if entry.uncompSize > MaxRuntimeExtractBytes || entry.compSize > MaxRuntimeArchiveBytes {
		return fmt.Errorf("%w: runtime library exceeds size limit", ErrDownloadFailed)
	}
	if entry.lhOff+30 > uint64(archiveSize) {
		return fmt.Errorf("%w: invalid ZIP local file header offset", ErrDownloadFailed)
	}

	// Read exact 30-byte Local File Header (extra_len here may differ from Central Directory).
	lh, err := fetchHTTPRangeBytes(ctx, client, nupkgURL, int64(entry.lhOff), int64(entry.lhOff+29), 30)
	if err != nil {
		return err
	}
	if len(lh) < 30 || lh[0] != 0x50 || lh[1] != 0x4B || lh[2] != 0x03 || lh[3] != 0x04 {
		return fmt.Errorf("%w: invalid ZIP local file header", ErrDownloadFailed)
	}
	lhNameLen := uint64(binary.LittleEndian.Uint16(lh[26:28]))
	lhExtraLen := uint64(binary.LittleEndian.Uint16(lh[28:30]))
	dataStart := entry.lhOff + 30 + lhNameLen + lhExtraLen
	if dataStart+entry.compSize > uint64(archiveSize) {
		return fmt.Errorf("%w: ZIP entry payload exceeds archive bounds", ErrDownloadFailed)
	}

	var body io.ReadCloser
	if entry.compSize == 0 {
		body = io.NopCloser(bytes.NewReader(nil))
	} else {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, nupkgURL, nil)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrDownloadFailed, err)
		}
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", dataStart, dataStart+entry.compSize-1))
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrDownloadFailed, err)
		}
		if resp.StatusCode != http.StatusPartialContent {
			_ = resp.Body.Close()
			return fmt.Errorf("%w: HTTP %d (expected 206 Partial Content)", ErrDownloadFailed, resp.StatusCode)
		}
		body = resp.Body
	}
	defer body.Close()

	var reader io.Reader = io.LimitReader(body, int64(entry.compSize))
	if entry.method == 8 {
		fr := flate.NewReader(reader)
		defer fr.Close()
		reader = fr
	}

	return writeVerifiedRuntimeFile(ctx, reader, int64(entry.uncompSize), entry.crc32, true, finalPath, spec, expectedSHA256, validateMagic, progress)
}

func extractRuntimeFromFullHTTPStream(
	ctx context.Context,
	resp *http.Response,
	targetDir string,
	spec onnxRuntimeSpec,
	expectedSHA256 string,
	progress func(done, total float64, msg string),
) (string, error) {
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("%w: HTTP %d", ErrDownloadFailed, resp.StatusCode)
	}
	tmpZip, err := os.CreateTemp(targetDir, "onnxruntime-*.nupkg.tmp")
	if err != nil {
		return "", err
	}
	tmpZipPath := tmpZip.Name()
	defer func() {
		_ = tmpZip.Close()
		_ = os.Remove(tmpZipPath)
	}()

	limited := io.LimitReader(resp.Body, MaxRuntimeArchiveBytes+1)
	buf := make([]byte, 32*1024)
	var downloaded int64
	var lastEmit time.Time
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, rerr := limited.Read(buf)
		if n > 0 {
			downloaded += int64(n)
			if downloaded > MaxRuntimeArchiveBytes {
				return "", fmt.Errorf("%w: runtime archive exceeds size limit", ErrDownloadFailed)
			}
			if _, werr := tmpZip.Write(buf[:n]); werr != nil {
				return "", werr
			}
			if progress != nil && time.Since(lastEmit) >= 100*time.Millisecond {
				lastEmit = time.Now()
				pct := 50.0
				if resp.ContentLength > 0 {
					pct = 10 + 75*(float64(downloaded)/float64(resp.ContentLength))
				}
				progress(min(85, pct), 100, fmt.Sprintf("Downloading ONNX Runtime (%.1f MB)...", float64(downloaded)/(1024*1024)))
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", fmt.Errorf("%w: %v", ErrDownloadFailed, rerr)
		}
	}
	if err := tmpZip.Close(); err != nil {
		return "", err
	}

	zr, err := zip.OpenReader(tmpZipPath)
	if err != nil {
		return "", fmt.Errorf("%w: invalid runtime package: %v", ErrDownloadFailed, err)
	}
	defer zr.Close()

	var primaryFile, companionFile *zip.File
	for _, f := range zr.File {
		switch f.Name {
		case spec.primaryEntry:
			primaryFile = f
		case spec.companionEntry:
			if spec.companionEntry != "" {
				companionFile = f
			}
		}
	}
	if primaryFile == nil {
		return "", fmt.Errorf("%w: package missing %s", ErrDownloadFailed, spec.primaryEntry)
	}

	CloseAISession()
	if companionFile != nil {
		crc, oerr := companionFile.Open()
		if oerr != nil {
			return "", fmt.Errorf("%w: %s", ErrDownloadFailed, pluginapi.RedactString(oerr.Error()))
		}
		cerr := writeVerifiedRuntimeFile(ctx, crc, int64(companionFile.UncompressedSize64), companionFile.CRC32, true, filepath.Join(targetDir, spec.companionName), spec, "", true, nil)
		_ = crc.Close()
		if cerr != nil {
			return "", cerr
		}
	}

	rc, err := primaryFile.Open()
	if err != nil {
		return "", fmt.Errorf("%w: %s", ErrDownloadFailed, pluginapi.RedactString(err.Error()))
	}
	finalPath := filepath.Join(targetDir, spec.primaryName)
	err = writeVerifiedRuntimeFile(ctx, rc, int64(primaryFile.UncompressedSize64), primaryFile.CRC32, true, finalPath, spec, expectedSHA256, true, progress)
	_ = rc.Close()
	if err != nil {
		return "", err
	}
	return finalPath, nil
}

func writeVerifiedRuntimeFile(
	ctx context.Context,
	src io.Reader,
	expectedSize int64,
	expectedCRC uint32,
	verifyCRC bool,
	finalPath string,
	spec onnxRuntimeSpec,
	expectedSHA256 string,
	validateMagic bool,
	progress func(done, total float64, msg string),
) error {
	if expectedSize <= 0 || expectedSize > MaxRuntimeExtractBytes {
		return fmt.Errorf("%w: invalid runtime library size", ErrDownloadFailed)
	}
	targetDir := filepath.Dir(finalPath)
	tmp, err := os.CreateTemp(targetDir, filepath.Base(finalPath)+"-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		_ = tmp.Close()
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	crcHash := crc32.NewIEEE()
	shaHash := sha256.New()
	limited := io.LimitReader(src, MaxRuntimeExtractBytes+1)
	buf := make([]byte, 32*1024)
	var written int64
	var header [8]byte
	headerLen := 0
	var lastEmit time.Time

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, rerr := limited.Read(buf)
		if n > 0 {
			if headerLen < len(header) {
				copied := copy(header[headerLen:], buf[:n])
				headerLen += copied
			}
			written += int64(n)
			if written > MaxRuntimeExtractBytes {
				return fmt.Errorf("%w: extracted runtime exceeds limit", ErrDownloadFailed)
			}
			if _, werr := tmp.Write(buf[:n]); werr != nil {
				return werr
			}
			_, _ = crcHash.Write(buf[:n])
			_, _ = shaHash.Write(buf[:n])
			if progress != nil && time.Since(lastEmit) >= 100*time.Millisecond {
				lastEmit = time.Now()
				pct := 10 + 85*(float64(written)/float64(expectedSize))
				progress(min(95, pct), 100, fmt.Sprintf("Downloading %s (%.1f / %.1f MB)...", spec.primaryName, float64(written)/(1024*1024), float64(expectedSize)/(1024*1024)))
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return fmt.Errorf("%w: %v", ErrDownloadFailed, rerr)
		}
	}

	if written != expectedSize {
		return fmt.Errorf("%w: truncated runtime library (%d of %d bytes)", ErrDownloadFailed, written, expectedSize)
	}
	if verifyCRC && crcHash.Sum32() != expectedCRC {
		return fmt.Errorf("%w: runtime CRC mismatch", ErrDownloadFailed)
	}
	if validateMagic && !validSharedLibHeader(header[:headerLen], spec.expectedMagic) {
		return fmt.Errorf("%w: downloaded file is not a valid %s shared library", ErrUnsupportedFormat, spec.expectedMagic)
	}
	if expectedSHA256 != "" {
		got := hex.EncodeToString(shaHash.Sum(nil))
		if !strings.EqualFold(got, expectedSHA256) {
			return ErrChecksumMismatch
		}
	}

	if err := tmp.Chmod(spec.mode); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := replaceFileAtomic(tmpPath, finalPath); err != nil {
		return err
	}
	cleanupTmp = false
	return nil
}

// FetchAIModelAndRuntimePaths ensures both u2netp.onnx and the ONNX Runtime shared
// library are installed, skipping whichever component is already resolved.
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
